// Command vdcm-monitor is the monitor binary. The roles it runs are chosen at
// start-up: --roles=api,collector,engine,notifier (default: all).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/alarmtimeline"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/appsettings"
	auditlog "vdcm-monitor/internal/audit"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/diskhealth"
	vdcmhealth "vdcm-monitor/internal/health"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/live"
	"vdcm-monitor/internal/mask"
	"vdcm-monitor/internal/metrics"
	"vdcm-monitor/internal/monitor"
	"vdcm-monitor/internal/notify"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/pathcheck"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/platform/health"
	"vdcm-monitor/internal/platform/logging"
	"vdcm-monitor/internal/query"
	"vdcm-monitor/internal/redundancy"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/scrape"
	"vdcm-monitor/internal/search"
	"vdcm-monitor/internal/selfmon"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/servicegroup"
	"vdcm-monitor/internal/servicetag"
	"vdcm-monitor/internal/sla"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/internal/tsdb"
	"vdcm-monitor/internal/vdcmxlsx"
	"vdcm-monitor/internal/webui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr *os.File, getenv func(string) string) int {
	if len(args) > 0 && args[0] == "migrate" {
		return runMigrate(args[1:], stdout, stderr, getenv)
	}
	fs := flag.NewFlagSet("vdcm-monitor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		rolesFlag  = fs.String("roles", "", "comma-separated roles: api,collector,engine,notifier (default: all)")
		configPath = fs.String("config", "", "path to a YAML configuration file")
		showVer    = fs.Bool("version", false, "print the version and exit")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVer {
		fmt.Fprintln(stdout, version)
		return 0
	}
	cfg, err := config.Load(*configPath, getenv)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	if *rolesFlag != "" {
		roles, err := config.ParseRoles(*rolesFlag)
		if err != nil {
			fmt.Fprintln(stderr, "configuration error:", err)
			return 2
		}
		cfg.Roles = roles
	}
	log := logging.New(stderr, cfg.LogLevel).With("version", version)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, log); err != nil {
		log.Error("exiting", "error", err)
		return 1
	}
	return 0
}

// runMigrate implements "vdcm-monitor migrate up|down|status".
func runMigrate(args []string, stdout, stderr *os.File, getenv func(string) string) int {
	if len(args) != 1 || (args[0] != "up" && args[0] != "down" && args[0] != "status") {
		fmt.Fprintln(stderr, "usage: vdcm-monitor migrate up|down|status   (uses VDCM_MON_DATABASE_URL)")
		return 2
	}
	cfg, err := config.Load("", getenv)
	if err != nil || cfg.DatabaseURL == "" {
		fmt.Fprintln(stderr, "VDCM_MON_DATABASE_URL is required")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch args[0] {
	case "up":
		err = store.Migrate(ctx, cfg.DatabaseURL)
	case "down":
		err = store.Rollback(ctx, cfg.DatabaseURL)
	case "status":
		var v int64
		var pending bool
		if v, pending, err = store.Current(ctx, cfg.DatabaseURL); err == nil {
			fmt.Fprintf(stdout, "version=%d pending=%v\n", v, pending)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "migrate:", err)
		return 1
	}
	return 0
}

// connectDB opens the pool, retrying while the database starts up.
func connectDB(ctx context.Context, dsn string, log *slog.Logger) (*pgxpool.Pool, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		pool, err := store.Open(ctx, dsn)
		if err == nil {
			return pool, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, err
		}
		log.Warn("database not ready, retrying", "error", err.Error())
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// apiDeps are the shared pieces the API handlers need.
type apiDeps struct {
	keys      *crypto.Keyring
	regStore  *registry.PGStore
	regSource *monitor.RegistrySource
	disc      *discovery.Service                            // nil when the collector role is not in this process
	redNow    func(ctx context.Context, vdcmID string) bool // reads and stores the redundancy state of a device now; nil with disc
	pathTrig  func()                                        // starts the path engine (nil when the engine role is not in this process)
	audit     *auditcfg.Service                             // nil without a master key
	engine    *correlation.Engine                           // nil when the engine role is not in this process
	paths     *path.Store                                   // nil when the engine role is not in this process
	self      *selfmon.Service                              // the monitor's view of itself (system health, banner, /metrics)
	masks     *maskRetention                                // alarm masks, retention and purge (maskretention.go)
	disk      *diskhealth.Service                           // disk space health (diskhealth.go)
	live      *live.Hub                                     // WebSocket hub of this process (live.go)
	red       *redWiring                                    // the one redundancy_model cache of the process (redundancy.go); nil: registerRoutes builds one
}

// mountAPI registers the /api/v1 routes of the api role.
func mountAPI(ctx context.Context, mux *http.ServeMux, pool *pgxpool.Pool, cfg config.Config, log *slog.Logger, d apiDeps) error {
	authSvc := auth.NewService(auth.NewPGStore(pool), clock.Real{}, auth.Config{CookieSecure: cfg.CookieSecure}, log)
	created, err := authSvc.EnsureBootstrapAdmin(ctx, cfg.BootstrapAdminUser, cfg.BootstrapAdminPassword)
	if err != nil {
		return fmt.Errorf("bootstrap administrator: %w", err)
	}
	if created {
		log.Info("created the bootstrap administrator", "user", cfg.BootstrapAdminUser)
	} else if n, err := auth.NewPGStore(pool).CountUsers(ctx); err == nil && n == 0 {
		log.Warn("there are no users and no bootstrap administrator is configured: nobody can sign in",
			"hint", "set VDCM_MON_BOOTSTRAP_ADMIN_USER and VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD")
	}

	// The password policy an administrator sets applies whenever a password is set (never to a sign-in). The
	// bootstrap administrator above is checked against the default policy: no setting exists before the first user.
	authSvc.SetPolicySource(appsettings.PolicySource{Store: &appsettings.Store{Pool: pool}, Log: log})

	d.live = newLiveHub(cfg)
	registerRoutes(ctx, mux, authSvc, pool, cfg, log, d)
	startLive(ctx, pool, d.live, log)

	// Housekeeping: drop expired sessions every hour.
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		st := auth.NewPGStore(pool)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n, err := st.DeleteExpiredSessions(ctx, time.Now()); err != nil {
					log.Warn("deleting expired sessions", "error", err.Error())
				} else if n > 0 {
					log.Info("deleted expired sessions", "count", n)
				}
			}
		}
	}()
	return nil
}

// registerRoutes mounts every route of the api role. It is separate from
// mountAPI (which also creates the bootstrap administrator and starts the
// housekeeping) so that a test can build the whole route table without a
// database and check the guard of each route (routes_test.go).
func registerRoutes(ctx context.Context, mux *http.ServeMux, authSvc *auth.Service, pool *pgxpool.Pool, cfg config.Config, log *slog.Logger, d apiDeps) {
	auth.NewHandlers(authSvc).Register(mux)

	// Device tags: the list of tags in use (the global tag filter's options). The filter itself is resolved by
	// devicetag.Resolver inside each endpoint that takes `deviceTag`.
	(&devicetag.Handlers{Store: devicetag.NewPGStore(pool), Auth: authSvc}).Register(mux)
	// Service tags: PATCH /services/{id} (tags of a merged service, engineer) and GET /service-tags.
	(&servicetag.Handlers{Store: servicetag.NewPGStore(pool), Auth: authSvc}).Register(mux)

	if d.keys == nil {
		log.Warn("no master key configured: the vDCM registry API is disabled")
	} else {
		h := &registry.Handlers{Store: d.regStore, Keys: d.keys, Auth: authSvc, Tester: registry.AdapterTester{},
			AllowLoopback: cfg.AllowLoopbackTargets, OnChange: d.regSource.Notify}
		if d.disc != nil {
			h.Discover = func(_ context.Context, id string) error { d.disc.Trigger(id, 0); return nil }
		}
		h.Register(mux)
		(&vdcmxlsx.Handlers{Reg: h, Auth: authSvc}).Register(mux) // Excel export and import of the vDCM list
		if d.audit != nil {
			(&auditcfg.Handlers{Service: d.audit, Registry: d.regStore, Auth: authSvc}).Register(mux)
		}
	}

	settings := &appsettings.Store{Pool: pool}
	red := d.red // the redundancy_model cache: the PUT of the setting drops it, the engines of this process read it
	if red == nil {
		red = newRedWiring(settings)
	}
	// protection: the rule behind the PROTECTED notes (5 s cache). The settings handlers: Services grouping, thumbnails, protection
	// rule, redundancy model.
	protection := &appsettings.ProtectionCache{Store: settings}
	(&appsettings.Handlers{Auth: authSvc, Store: settings, ProtectionCache: protection, RedundancyModelCache: red.cache}).Register(mux)
	// Service paths (M4-06): the engine role keeps them current; the API
	// computes one on demand when it is missing or stale.
	ps := d.paths
	if ps == nil {
		ps = red.PathStore(&path.Store{Pool: pool, Clock: clock.Real{}, Log: log})
	}
	// The service list and detail say whether a service is protected and on its backup (service.redundancy), from the
	// same live paths the Path tab serves.
	(&query.Handlers{Pool: pool, Auth: authSvc, Clock: clock.Real{}, Settings: settings, Protection: protection, Paths: ps}).Register(mux)
	(&search.Handlers{Pool: pool, Auth: authSvc}).Register(mux) // top-bar search
	// Notification channels and rules, delivery log, maintenance windows, silences (M6-03..05).
	mountNotify(mux, pool, authSvc, d.keys, cfg)
	hub := d.live // the WebSocket hub (GET /api/v1/ws); a route-table test passes none
	if hub == nil {
		hub = newLiveHub(cfg)
	}
	mountLive(ctx, mux, hub, authSvc, log)
	mountSLA(mux, pool, authSvc) // service timeline and reports
	d.masks.mount(mux, authSvc)  // alarm masks, retention and purge
	if d.disk != nil {
		(&diskhealth.Handlers{Auth: authSvc, Service: d.disk}).Register(mux) // disk space, thresholds, cleanup
	}
	mountAlarmPolicy(mux, pool, authSvc, log) // editable alarm policy overrides (M5-08)
	// Host and application health of a vDCM (M3-03, M3-07).
	(&vdcmhealth.Handlers{Store: &vdcmhealth.Store{Pool: pool}, Auth: authSvc, Clock: clock.Real{}}).Register(mux)

	eng := d.engine
	if eng == nil { // the API only reads and decides; the engine role does the computing
		eng = red.Correlation(&correlation.Engine{Pool: pool, Clock: clock.Real{}, Log: log})
		go eng.Hosts.Run(ctx) // Explain shows the DNS state; this process has no engine to run it
	}
	(&correlation.Handlers{Pool: pool, Auth: authSvc, Clock: clock.Real{}, Engine: eng}).Register(mux)

	(&path.Handlers{Store: ps, Auth: authSvc}).Register(mux)
	mountActions(mux, pool, authSvc, ps, d, log)                        // redundancy actions of a service (switch main/backup by hand)
	thumbs := mountThumbnails(mux, pool, authSvc, ps, settings, d, log) // live thumbnails of a service's path (M6-01)
	mountReadiness(mux, pool, authSvc, thumbs, d, log)                  // what a vDCM needs switched on for the monitor to see it
	mountUpgrade(ctx, mux, pool, authSvc, d, osEnv, log)                // device software upgrade: packages, jobs, backups
	mountPids(mux, pool, authSvc, settings, d, log)                     // PID list and per-PID bit rates of an input or output, read on demand
	mountRebuild(ctx, mux, pool, authSvc, eng, ps, red, d, log)         // Admin: rebuild discovery, services and paths

	// Metric charts (M3-02): the store is optional, queries answer partial without it.
	var store metrics.Store
	if cfg.TSDBURL != "" {
		store = &tsdb.Client{BaseURL: cfg.TSDBURL}
	}
	metricsSvc := metrics.New(metrics.PGInventory{Pool: pool, Groups: &servicegroup.Resolver{Q: pool}}, store)
	// The custom metrics of the administrator (Admin > Metrics): the effective catalogue is the built-in one plus the
	// stored ones, swapped when the setting is saved here and refreshed from the database for a save on another process.
	metricsSvc.Custom = metrics.NewDefaultCustom(log)
	if pool != nil { // the route tests register the routes without a database
		go metricsSvc.Custom.Run(ctx, &metrics.CustomStore{Pool: pool}, metrics.CustomRefresh)
	}
	(&metrics.Handlers{Service: metricsSvc, Auth: authSvc}).Register(mux)
	(&metrics.CustomHandlers{Auth: authSvc, Store: &metrics.CustomStore{Pool: pool}, Runtime: metricsSvc.Custom, Service: metricsSvc}).Register(mux)

	// Alarm timeline graphs (service and vDCM Metrics tabs). The audit store only reads the stored
	// results, so it needs no master key.
	(&alarmtimeline.Handlers{Service: &alarmtimeline.Service{Store: alarmtimeline.PGStore{Pool: pool, Groups: &servicegroup.Resolver{Q: pool}}, Audit: auditcfg.NewPGStore(pool), Clock: clock.Real{}, Log: log}, Auth: authSvc}).Register(mux)

	// Admin: audit log viewer and the monitor's own health (system page, banner, /metrics).
	(&auditlog.Handlers{Source: &auditlog.PGSource{Pool: pool}, Auth: authSvc, Clock: clock.Real{}}).Register(mux)
	if d.self != nil {
		(&selfmon.Handlers{Service: d.self, Auth: authSvc}).Register(mux)
	}
}

// pathStore returns the store of the path engine, nil without one.
// pathTrigger is the engine's Trigger, or nil when the engine role is not in this process.
func pathTrigger(e *path.Engine) func() {
	if e == nil {
		return nil
	}
	return e.Trigger
}

func pathStore(e *path.Engine) *path.Store {
	if e == nil {
		return nil
	}
	return e.Store
}

// serve starts every enabled role and blocks until ctx is cancelled or a role
// fails, then shuts everything down within the grace period.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	tlsMgr, err := setupTLS(cfg, log)
	if err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	checks := health.New()
	checks.CacheFor = 3 * time.Second // /readyz is public and its schema check opens a database connection: one run serves every caller of 3 s
	mux := http.NewServeMux()
	checks.Register(mux)
	sm := newSelfMonitor(cfg)

	var supervisor *collector.Supervisor
	var healthUpdater *service.HealthUpdater
	var notifier *notify.Notifier
	var engine *correlation.Engine
	var pathEngine *path.Engine
	var alarmEngine *incident.Engine
	var redundancyEngine *redundancy.Engine // redundancy_lost and running_on_backup
	var pathCheckEngine *pathcheck.Engine   // path_inconsistent: findings of the path check (docs/DESIGN_PATH_PAIR_ROBUST.md section 9)
	var redundancyMasks *mask.Cache
	var slaJob *sla.Job
	var masks *maskRetention
	var disk *diskhealth.Service          // disk space health: sampling (engine role), alarms, cleanup
	var red *redWiring                    // the redundancy_model cache shared by the engines, the loops and the API (redundancy.go)
	var pruneShadow func(context.Context) // hourly prune of redundancy_shadow (engine role)
	if cfg.DatabaseURL != "" {
		if cfg.AutoMigrate {
			log.Info("applying database migrations")
			if err := store.Migrate(ctx, cfg.DatabaseURL); err != nil {
				return err
			}
		}
		pool, err := connectDB(ctx, cfg.DatabaseURL, log)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		defer pool.Close()
		sm.attachDB(pool, cfg.DatabaseURL)
		red = newRedWiring(&appsettings.Store{Pool: pool})
		masks = newMaskRetention(pool, cfg, log)
		disk = newDiskHealth(pool, cfg, log, masks.job, sm, cfg.Has(config.RoleEngine))
		classParams := &alarm.PGParams{Pool: pool, Clock: clock.Real{}}        // soak and flap parameters (alarm_class_policy)
		alarmOverrides, alarmParams := alarmPolicyOverrides(pool, classParams) // operator overrides over it (alarm_override)

		var keys *crypto.Keyring
		if cfg.MasterKeyFile != "" {
			if keys, err = crypto.KeyringFromFile(cfg.MasterKeyFile); err != nil {
				return fmt.Errorf("master key: %w", err)
			}
		} else {
			log.Warn("no master key configured: vDCM credentials cannot be stored or read")
		}
		if cfg.Has(config.RoleEngine) {
			healthUpdater = &service.HealthUpdater{Pool: pool, Clock: clock.Real{}, Log: log}
			slaJob = newSLAJob(pool, log)
			healthUpdater.AfterRefresh = slaJob.Beat // coverage: the time health was being computed
			pruneShadow = func(c context.Context) { RunShadowPrune(c, pool, log) }
			engine = red.Correlation(&correlation.Engine{Pool: pool, Clock: clock.Real{}, Log: log})
			pathEngine = &path.Engine{Store: red.PathStore(&path.Store{Pool: pool, Clock: clock.Real{}, Log: log}), Log: log}
			// The alarm engine: soak and flap timers, impact, root-cause roll-up and incidents (M5-01..M5-03).
			protection := &appsettings.ProtectionCache{Store: &appsettings.Store{Pool: pool}} // the engines read the rule through it
			alarmEngine = red.Incident(&incident.Engine{Pool: pool, Clock: clock.Real{}, Log: log, OnChange: pathEngine.Trigger, Protection: protection,
				Lifecycle: &alarm.Lifecycle{Pool: pool, Clock: clock.Real{}, Log: log, Params: alarmParams}}, pathEngine.Store)
			// Monitor alarms about the protection of services (redundancy_lost, running_on_backup): evaluated from the stored paths.
			redundancyMasks = &mask.Cache{Pool: pool, Clock: clock.Real{}, Log: log}
			redundancyEngine = red.Redundancy(&redundancy.Engine{Pool: pool, Clock: clock.Real{}, Log: log, Protection: protection,
				Alarms: &alarm.Monitor{Pool: pool, Clock: clock.Real{}, Log: log, Masker: redundancyMasks}})
			redundancyEngine.Observe = sm.observer("redundancy")
			pathCheckEngine = &pathcheck.Engine{Pool: pool, Clock: clock.Real{}, Log: log,
				Alarms: &alarm.Monitor{Pool: pool, Clock: clock.Real{}, Log: log, Masker: redundancyMasks}}
			pathCheckEngine.Observe = sm.observer("pathcheck")
			sm.rec.Register(selfmon.LoopSpec{Name: "pathcheck", Kind: selfmon.KindEngine, Interval: pathcheck.DefaultInterval})   // informational
			sm.rec.Register(selfmon.LoopSpec{Name: "redundancy", Kind: selfmon.KindEngine, Interval: redundancy.DefaultInterval}) // informational
			healthUpdater.Observe, engine.Observe, pathEngine.Observe = sm.observer("health_updater"), sm.observer("correlation"), sm.observer("path")
			sm.engineLoops(map[string]time.Duration{"health_updater": 5 * time.Second, "correlation": correlation.DefaultInterval, "path": path.DefaultInterval})
		}
		regStore := registry.NewPGStore(pool)
		regSource := &monitor.RegistrySource{Store: regStore}

		var audit *auditcfg.Service // alarm-settings audit (M6-08): hourly loop and on-demand API
		if keys != nil {
			audit = monitor.NewAuditService(pool, regStore, keys, log)
		}

		var disc *discovery.Service
		var redNow func(ctx context.Context, vdcmID string) bool // reads the redundancy state of a device now (nil: collector role elsewhere)
		if keys != nil && cfg.Has(config.RoleCollector) {
			observed := monitor.NewObserved(clock.Real{})
			loops := &monitor.Loops{Pool: &monitor.ClientPool{Store: regStore, Keys: keys}, Observed: observed}
			disc = &discovery.Service{
				Clients: loops.ReaderFor, Log: log, Clock: clock.Real{},
				Applier: &discovery.Applier{Pool: pool, Clock: clock.Real{}, Log: log},
			}
			loops.Discovery = disc
			// A pair shows the same streams on both devices, but each is discovered on its own timer: a change
			// on one sends its redundancy partners to be discovered soon (docs/ARCHITECTURE.md §7.4).
			peers := &monitor.PeerRefresher{Clock: clock.Real{}, Log: log, Trigger: disc.Trigger,
				Peers: (&correlation.HAStore{Pool: pool}).Peers}
			syncer := red.Syncer(&service.Syncer{Pool: pool, Clock: clock.Real{}, Log: log})
			disc.After = func(ctx context.Context, id string, dres discovery.Result) error {
				observed.Discovery(id, dres)
				if dres.Changed() {
					peers.Changed(ctx, id)
				}
				res, err := syncer.Sync(ctx, id)
				if engine != nil && dres.Changed() {
					engine.Trigger() // links and cross-device services follow the inventory
				}
				if pathEngine != nil && (dres.Changed() || dres.GroupsChanged || dres.FlagsChanged > 0) {
					// So do the service paths, once the correlation has settled. A moved carrying leg is no change of the
					// topology (Changed), but it is a new path version: the inventory after a manual switch used to leave
					// the path to the next 30 s tick.
					pathEngine.Trigger()
				}
				if err == nil && res.Changed() {
					log.Info("services updated", "vdcm", id, "created", res.Created, "updated", res.Updated, "retired", res.Retired)
				}
				return err
			}
			alarms := &monitor.AlarmLoops{Pool: loops.Pool, Store: regStore, DB: pool, Log: log, StatusAlarms: red.StatusAlarms(),
				Ingestor: &alarm.Ingestor{Pool: pool, Clock: clock.Real{}, Log: log, Params: alarmParams, Overrides: alarmOverrides, Masker: masks.cache}}
			// The redundancy state loop (every enabled device, only in shadow and groups) and the splice monitor (only with
			// spliceMonitor on): both ask the setting on every tick, so a change needs no restart.
			stateLoopsOf := red.StateLoopsOf(pool, loops.Pool, func(id string) { disc.Trigger(id, 0) }, func(string) {
				if pathEngine != nil {
					pathEngine.Trigger() // the carrying leg moved: the stored path follows now, not at the next 30 s tick
				}
			}, log)
			stateLoops := red.notLegacy(stateLoopsOf.Factory())
			redNow = red.StateNow(stateLoopsOf)
			spliceLoops := red.SpliceLoops(pool, loops.Pool, log)

			// Metrics scraping (docs/TASKS.md M2-02) and the alarms the monitor
			// raises itself (M2-06). One Scraper and one Differ serve every vDCM.
			// The series go to VictoriaMetrics through scrapeSink.Series (below).
			monAlarms := &alarm.Monitor{Pool: pool, Clock: clock.Real{}, Log: log, Masker: masks.cache}
			scrapeSink := &monitor.ScrapeSink{Pool: pool, Alarms: monAlarms, Clock: clock.Real{}, Log: log}
			scrapes := &monitor.ScrapeLoops{
				Scraper: scrape.New(scrape.Config{}), Differ: scrape.NewDiffer(clock.Real{}, 0),
				Sink: scrapeSink, Observed: observed, AfterService: scrapeSink.Evaluate,
			}
			// Families the drop list removes are stored while a custom metric reads them (internal/metrics/custom.go).
			// This role keeps its own copy of the setting, refreshed from the database.
			customMetrics := metrics.NewDefaultCustom(log)
			go customMetrics.Run(ctx, &metrics.CustomStore{Pool: pool}, metrics.CustomRefresh)
			scrapes.Keep = customMetrics.KeepFamily
			if cfg.TSDBURL != "" { // series go to VictoriaMetrics (M3-01); never blocks, drops oldest when it cannot send
				tw := tsdb.NewWriter(tsdb.WriterConfig(cfg, log))
				tw.Start(ctx)
				defer func() { cancel(); tw.Close() }()
				scrapeSink.Series = tw
				sm.svc.TSDBWriter = tw.TargetStats
			}
			states := &monitor.StateLoops{Observed: observed, Alarms: monAlarms, Log: log}
			// Host and application health of each vDCM (M3-03, M3-07): the recorder
			// reads the same scrapes, the loops poll the device status and licence
			// and raise the host alarms.
			hrec, hloops := monitor.NewHealth(pool, loops.Pool, monAlarms, log)
			scrapeSink.Also = hrec
			supervisor, err = collector.New(collector.Config{
				Registry: regSource, Clock: clock.Real{}, Logger: log,
				Factory: sm.rec.WatchFactory(monitor.Compose(loops.Factory(), alarms.Factory(), scrapes.Factory(), states.Factory(), hloops.Factory(), audit.Factory(), stateLoops, spliceLoops)),
				Metrics: sm.rec,
				Sink:    &monitor.ReachabilitySink{Pool: pool, Log: log},
			})
			if err != nil {
				return fmt.Errorf("collector: %w", err)
			}
			states.Reach = supervisor.Reachability
			sm.rec.SetActiveTargets(supervisor.Targets)
		}
		wireMaintenance(healthUpdater, pool) // services under a maintenance window report MAINTENANCE
		if cfg.Has(config.RoleNotifier) {
			notifier = newNotifier(pool, keys, cfg, log)
		}
		if cfg.Has(config.RoleAPI) {
			if err := mountAPI(ctx, mux, pool, cfg, log, apiDeps{keys: keys, regStore: regStore, regSource: regSource, disc: disc, redNow: redNow, pathTrig: pathTrigger(pathEngine), audit: audit, engine: engine, paths: pathStore(pathEngine), self: sm.svc, masks: masks, disk: disk, red: red}); err != nil {
				return err
			}
		}
		checks.Add("database", func(c context.Context) error { return pool.Ping(c) })
		checks.Add("schema", func(c context.Context) error {
			_, pending, err := store.Current(c, cfg.DatabaseURL)
			if err != nil {
				return err
			}
			if pending {
				return errors.New("migrations pending")
			}
			return nil
		})
	}
	if cfg.TSDBURL != "" {
		checks.Add("tsdb", func(c context.Context) error {
			req, _ := http.NewRequestWithContext(c, http.MethodGet, cfg.TSDBURL+"/health", nil)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("tsdb returned %d", res.StatusCode)
			}
			return nil
		})
	}

	if !cfg.Has(config.RoleAPI) { // no session auth here: /metrics answers loopback callers only
		(&selfmon.Handlers{Service: sm.svc}).Register(mux)
	}

	var wg sync.WaitGroup
	errc := make(chan error, len(cfg.Roles)+1)

	if red != nil { // alarm.UseCatalogueV2 follows the setting catalogueV2 in every role that classifies alarms
		wg.Add(1)
		go func() { defer wg.Done(); red.RunCatalogue(ctx) }()
	}

	for _, r := range cfg.Roles {
		r := r
		log.Info("starting role", "role", r)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer log.Info("role stopped", "role", r)
			if r == config.RoleCollector && supervisor != nil {
				wg.Add(1)
				go func() { defer wg.Done(); masks.runCollector(ctx) }() // the alarm mask cache
				if err := supervisor.Run(ctx); err != nil && ctx.Err() == nil {
					errc <- fmt.Errorf("collector: %w", err)
					cancel()
				}
				return
			}
			if r == config.RoleEngine && healthUpdater != nil {
				if pruneShadow != nil {
					wg.Add(1)
					go func() { defer wg.Done(); pruneShadow(ctx) }() // the shadow records of the redundancy rebuild live 7 days
				}
				if engine != nil {
					wg.Add(1)
					go func() {
						defer wg.Done()
						engine.Run(ctx, correlation.DefaultInterval)
					}()
					if engine.Hosts != nil { // the DNS answers the correlation reads, looked up in the background (never in a run)
						wg.Add(1)
						go func() { defer wg.Done(); engine.Hosts.Run(ctx) }()
					}
				}
				if pathEngine != nil {
					wg.Add(1)
					go func() {
						defer wg.Done()
						pathEngine.Run(ctx, path.DefaultInterval)
					}()
				}
				if alarmEngine != nil {
					wg.Add(1)
					go func() {
						defer wg.Done()
						alarmEngine.Run(ctx, incident.DefaultInterval)
					}()
				}
				if redundancyEngine != nil {
					wg.Add(2)
					go func() { defer wg.Done(); redundancyMasks.Run(ctx) }() // masks reach this engine within seconds
					go func() { defer wg.Done(); redundancyEngine.Run(ctx, redundancy.DefaultInterval) }()
				}
				if pathCheckEngine != nil {
					wg.Add(1)
					go func() { defer wg.Done(); pathCheckEngine.Run(ctx, pathcheck.DefaultInterval) }()
				}
				if slaJob != nil {
					wg.Add(1)
					go func() {
						defer wg.Done()
						slaJob.Run(ctx)
					}()
				}
				if masks != nil {
					wg.Add(1)
					go func() { defer wg.Done(); masks.runEngine(ctx) }() // retention job and mask sweeper
				}
				if disk != nil {
					wg.Add(1)
					go func() { defer wg.Done(); runDiskHealth(ctx, disk) }() // disk space: sampling, alarms, preventive cleanup
				}
				healthUpdater.Run(ctx, 5*time.Second)
				return
			}
			if r == config.RoleNotifier && notifier != nil {
				notifier.Run(ctx)
				return
			}
			// The other roles are filled in by later tasks; for now each one
			// holds its place and stops on shutdown.
			<-ctx.Done()
		}()
	}

	if cfg.Has(config.RoleAPI) {
		// Unknown API paths answer in JSON; everything else is the web UI.
		mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteProblem(w, r, http.StatusNotFound, "no such API resource")
		})
		mux.Handle("/", webui.Handler())
	}

	srv := newServer(cfg, mux)
	srv.ErrorLog = httpErrorLog(log)
	withTLSGate(srv, mux, tlsMgr)
	if tlsMgr != nil {
		go runTLS(ctx, tlsMgr)
	}
	if cfg.ListenAddr != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Info("listening", "addr", cfg.ListenAddr, "tls", cfg.EffectiveTLSMode())
			if err := listen(srv, tlsMgr); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("http server: %w", err)
				cancel()
			}
		}()
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errc:
	}
	log.Info("shutting down", "grace", cfg.ShutdownGrace.String())
	shutCtx, done := context.WithTimeout(context.Background(), cfg.ShutdownGrace)
	defer done()
	if cfg.ListenAddr != "" {
		_ = srv.Shutdown(shutCtx)
	}
	cancel()
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-shutCtx.Done():
		log.Warn("roles did not stop within the grace period")
	}
	return runErr
}
