package correlation

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/hostid"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/service"
)

// Values of the redundancy_model setting the engine reads (appsettings.ModelLegacy and so on; repeated here so that this
// package does not import appsettings). Anything else is read as legacy.
const (
	modelLegacy = "legacy"
	modelShadow = "shadow"
	modelGroups = anchorModelGroups
)

// DefaultInterval is how often the engine looks for changes it was not told
// about (another process, a registry edit).
const DefaultInterval = 15 * time.Second

// Engine keeps links and cross-device services in step with the inventory. It
// runs in the engine role: a periodic loop plus a trigger after discovery.
type Engine struct {
	Pool   *pgxpool.Pool
	Clock  clock.Clock
	Log    *slog.Logger
	Limits Limits
	// Observe, if set, is told how long every periodic run took and whether it
	// failed (system health page, internal/selfmon).
	Observe func(d time.Duration, err error)
	// Model returns the redundancy_model setting: "legacy", "shadow" or "groups" (appsettings.RedundancyModelCache.Model
	// has this signature). nil, or any other value, is legacy. In groups the services are formed by the groups model
	// (any failure of it falls back to the legacy plan for that cycle); in shadow the legacy result is applied and
	// the groups plan is only compared with it, in redundancy_shadow.
	Model func(ctx context.Context) string
	// NameJoinOff returns the kill switch of the name twin (appsettings.RedundancyModel.PairNameJoinOff has this
	// shape through the cache): true switches the rule off. nil means on.
	NameJoinOff func(ctx context.Context) bool
	// HostFormsOff returns the kill switch of the host identity of the keys (appsettings.RedundancyModel.HostFormsOff): true makes keys
	// match as stored. nil means on.
	HostFormsOff func(ctx context.Context) bool
	// ProgrammeSplitOff and FallbackNamesOff are the kill switches of the programme split and of the fallback names of the single-device
	// builder (appsettings.RedundancyModel.ProgrammeSplitOff / FallbackNamesOff). nil means on. The Syncers form the same services and must
	// be given the same switches.
	ProgrammeSplitOff, FallbackNamesOff func(ctx context.Context) bool
	// GenericNameJoinOff is the kill switch of the safe pairing of the services of a linked stream (appsettings.RedundancyModel.GenericNameJoinOff):
	// true pairs by any matching name or service id again. nil means on.
	GenericNameJoinOff func(ctx context.Context) bool
	// Hosts is the asynchronous resolver whose table the run reads (internal/hostid). nil: no names are resolved, only the
	// registered hosts and aliases of the devices identify them. The engine tells it which names matter and never waits for it;
	// a change of its table triggers a run (the resolver's OnChange is set to Trigger by the wiring) and is part of the fingerprint.
	Hosts *hostid.Resolver

	once    sync.Once
	trigger chan struct{}

	mu         sync.Mutex // serialises runs in this process
	lastFP     string
	lastModel  string
	lastShadow string // the key of the shadow records last written
	// rel is what the DNS table matters for (devices' names and addresses) as of the last run; the fingerprint digests only that.
	rel   *hostid.Relevance
	relMu sync.Mutex // rel is read by the identity list from another goroutine

	// The identity list (identity_basis.go) is the whole correlation computed once per input state: cached by the engine fingerprint, the
	// model, the switches and the DNS digest, so that viewers asking for it do not each recompute everything.
	idMu    sync.Mutex
	idFP    string
	idCache []ServiceIdentity
	ovCache map[string]OverrideResult
	last    ApplyResult

	// inject, set by tests, runs at the start of every computation (a fault to prove the fallback).
	inject func(Snapshot)
}

func (e *Engine) init() { e.once.Do(func() { e.trigger = make(chan struct{}, 1) }) }

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

// Trigger asks for a run soon. It never blocks, and requests that arrive
// while one is pending are merged.
func (e *Engine) Trigger() {
	e.init()
	select {
	case e.trigger <- struct{}{}:
	default:
	}
}

// Run loops until ctx is cancelled: a run every interval, and one whenever
// Trigger is called.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	e.init()
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		started := time.Now()
		res, err := e.RunOnce(ctx, false)
		if e.Observe != nil && ctx.Err() == nil {
			e.Observe(time.Since(started), err)
		}
		if err != nil {
			if ctx.Err() == nil {
				e.log().Warn("correlation run failed", "error", err.Error())
			}
		} else if res.Changed() {
			e.log().Info("correlation updated",
				"links_created", res.LinksCreated, "links_updated", res.LinksUpdated, "links_removed", res.LinksRemoved,
				"services_created", res.ServicesCreated, "services_updated", res.ServicesUpdated, "services_retired", res.ServicesRetired,
				"keys_added", res.KeysAdded, "keys_removed", res.KeysRemoved)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.trigger:
			// Let a burst of discoveries settle before reading everything.
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
}

// model reads the setting.
func (e *Engine) model(ctx context.Context) string {
	if e.Model == nil {
		return modelLegacy
	}
	switch m := e.Model(ctx); m {
	case modelShadow, modelGroups:
		return m
	}
	return modelLegacy
}

func (e *Engine) programmeSplitOff(ctx context.Context) bool {
	return e.ProgrammeSplitOff != nil && e.ProgrammeSplitOff(ctx)
}

func (e *Engine) genericNameJoinOff(ctx context.Context) bool {
	return e.GenericNameJoinOff != nil && e.GenericNameJoinOff(ctx)
}

func (e *Engine) fallbackNamesOff(ctx context.Context) bool {
	return e.FallbackNamesOff != nil && e.FallbackNamesOff(ctx)
}

func (e *Engine) setRel(r *hostid.Relevance) { e.relMu.Lock(); e.rel = r; e.relMu.Unlock() }
func (e *Engine) getRel() *hostid.Relevance {
	e.relMu.Lock()
	defer e.relMu.Unlock()
	return e.rel
}

func (e *Engine) hostFormsOff(ctx context.Context) bool {
	return e.HostFormsOff != nil && e.HostFormsOff(ctx)
}

func (e *Engine) nameJoinOff(ctx context.Context) bool {
	return e.NameJoinOff != nil && e.NameJoinOff(ctx)
}

// RunOnce computes and stores one round. Unless force is set it does nothing
// when the inputs have not changed since the last round (one fingerprint
// query). The result counts what was written; it is zero when nothing changed.
//
// In the groups model a failure of the round (a panic in the model, a write that fails) is logged and the round runs
// again with the legacy model, so a fault of the new model costs one cycle of the old behaviour and never retires a
// service. In the shadow model the legacy round is the round; the comparison is made after it committed and can only
// log.
func (e *Engine) RunOnce(ctx context.Context, force bool) (ApplyResult, error) {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()

	return e.runLocked(ctx, force, false)
}

// RunFresh is RunOnce (forced) as a fresh installation would compute the round: the stored services are not read by the rules
// (FreshRun), only reconciled with, so that every service keeps its ID and history where its members overlap. It is the regroup step of
// the Admin rebuild (internal/rebuild, docs/DESIGN_REBUILD_DISCOVERY.md); the periodic loop never calls it.
func (e *Engine) RunFresh(ctx context.Context) (ApplyResult, error) {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runLocked(ctx, true, true)
}

// runLocked is the body of RunOnce and RunFresh; e.mu is held.
func (e *Engine) runLocked(ctx context.Context, force, fresh bool) (ApplyResult, error) {
	model := e.model(ctx)
	res, err := e.runOnce(ctx, force, model, fresh)
	if err != nil && model == modelGroups && ctx.Err() == nil {
		e.log().Warn("correlation: the groups model failed, the legacy model runs for this cycle", "error", err.Error())
		res, err = e.runOnce(ctx, true, modelLegacy, fresh)
		e.lastModel = "" // look at the groups model again next cycle
	}
	return res, err
}

// switches are the kill switches a round reads, each an input of the fingerprint.
type switches struct{ hostOff, splitOff, namesOff, pairOff, nameOff bool }

func (e *Engine) switches(ctx context.Context) switches {
	return switches{hostOff: e.hostFormsOff(ctx), splitOff: e.programmeSplitOff(ctx), namesOff: e.fallbackNamesOff(ctx),
		pairOff: e.genericNameJoinOff(ctx), nameOff: e.nameJoinOff(ctx)}
}

func (e *Engine) runOnce(ctx context.Context, force bool, model string, fresh bool) (ApplyResult, error) {
	fp, err := fingerprint(ctx, e.Pool)
	if err != nil {
		return ApplyResult{}, err
	}
	if model != modelLegacy {
		// The redundancy groups are inputs of the groups model (the leg verdicts) and of the shadow relations; their
		// content hash leaves out the active flags, which the fast loop writes every 30 s.
		var g string
		if err := e.Pool.QueryRow(ctx, groupsFingerprintSQL).Scan(&g); err != nil {
			return ApplyResult{}, err
		}
		fp += "|" + g
	}
	dnsDigest := ""
	if e.Hosts != nil {
		dnsDigest = hostid.Digest(e.Hosts.Table(), e.getRel())
	}
	if dnsDigest != "" {
		fp += "|dns:" + dnsDigest // the resolution table is an input of the run
	}
	sw := e.switches(ctx)
	if sw.hostOff {
		fp += "|hf-off"
	}
	if sw.splitOff {
		fp += "|ps-off"
	}
	if sw.namesOff {
		fp += "|fn-off"
	}
	if sw.pairOff {
		fp += "|gn-off"
	}
	if sw.nameOff {
		fp += "|nj-off" // the switch is an input of the run: turning it on or off makes the next run compute
	}
	if !force && fp == e.lastFP && model == e.lastModel {
		return ApplyResult{}, nil
	}
	tx, err := e.Pool.Begin(ctx)
	if err != nil {
		return ApplyResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	res, snap, _, err := e.applyTx(ctx, tx, model, sw, fresh)
	if err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	e.lastFP, e.lastModel, e.last = fp, model, res
	if model == modelShadow {
		res.ShadowRecords = e.shadow(ctx, snap)
		e.last = res
	}
	return res, nil
}

// applyTx computes one round on the state tx sees and writes it into tx, which the caller commits or rolls back.
func (e *Engine) applyTx(ctx context.Context, tx pgx.Tx, model string, sw switches, fresh bool) (ApplyResult, Snapshot, Output, error) {
	// The Syncers write the same service tables; take their lock first so that
	// the snapshot below is not older than their last commit.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, service.AdvisoryLockKey); err != nil {
		return ApplyResult{}, Snapshot{}, Output{}, err
	}
	snap, err := loadSnapshot(ctx, tx)
	if err != nil {
		return ApplyResult{}, snap, Output{}, err
	}
	snap.Limits = e.Limits
	snap.NoNameTwin = sw.nameOff
	snap.NoHostForms = sw.hostOff
	snap.NoProgrammeSplit, snap.NoFallbackNames = sw.splitOff, sw.namesOff
	snap.NoSafePairing = sw.pairOff
	e.attachHosts(&snap)
	e.setRel(hostid.RelevanceOf(HostDevices(snap.Devices), snap.Hosts)) // runOnce sets it; Compute does not
	if model == modelGroups {
		snap.Model = modelGroups
	}
	out := e.compute(snap, fresh)
	res, err := apply(ctx, tx, snap, out, e.Clock.Now())
	if err != nil {
		return res, snap, out, err
	}
	if snap.Model == modelGroups {
		res.ProgrammesSet = e.recordProgrammes(ctx, tx, out.Services.Programmes)
	}
	return res, snap, out, nil
}

// ApplyIn computes one round (RunFresh's when fresh is set, RunOnce's otherwise) and writes it into tx without committing: the caller
// reads what the round would leave behind and rolls back (the dry run of the Admin rebuild). It returns the snapshot the round read and
// its output. There is no fallback to the legacy model here: an error is the dry run's answer.
func (e *Engine) ApplyIn(ctx context.Context, tx pgx.Tx, fresh bool) (ApplyResult, Snapshot, Output, error) {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyTx(ctx, tx, e.model(ctx), e.switches(ctx), fresh)
}

// compute runs the pure computation (FreshRun when fresh is set); a panic of the groups model is logged and answered by the legacy
// model.
func (e *Engine) compute(snap Snapshot, fresh bool) (out Output) {
	run := Run
	if fresh {
		run = FreshRun
	}
	if snap.Model == modelGroups {
		defer func() {
			if r := recover(); r != nil {
				e.log().Error("correlation: the groups model panicked, the legacy model runs for this cycle", "panic", fmt.Sprint(r))
				legacy := snap
				legacy.Model = ""
				out = run(legacy)
			}
		}()
	}
	if e.inject != nil {
		e.inject(snap)
	}
	return run(snap)
}

// groupsFingerprintSQL hashes the stored redundancy groups without their active flags.
const groupsFingerprintSQL = `SELECT coalesce(md5(string_agg(g.id || g.content_hash, ',' ORDER BY g.id)), '') FROM redundancy_group g`

// recordProgrammes writes the verdicts of the leg join into redundancy_leg.programme (redstore.SetProgramme, the one
// writer). It runs in a savepoint: a failure is logged and leaves the round as it was. It returns how many legs
// changed.
func (e *Engine) recordProgrammes(ctx context.Context, tx pgx.Tx, vs []LegProgramme) (n int) {
	if len(vs) == 0 {
		return 0
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		e.log().Warn("correlation: leg programmes not recorded", "error", err.Error())
		return 0
	}
	defer func() {
		if err != nil {
			_ = sp.Rollback(ctx)
			n = 0
			e.log().Warn("correlation: leg programmes not recorded", "error", err.Error())
			return
		}
		if err = sp.Commit(ctx); err != nil {
			n = 0
			e.log().Warn("correlation: leg programmes not recorded", "error", err.Error())
		}
	}()
	legs := map[string]bool{}
	for _, v := range vs {
		for _, l := range v.Legs {
			legs[l] = true
		}
	}
	var groups []redgroup.Group
	if groups, err = redstore.Load(ctx, sp, redstore.Filter{LegEntityIDs: sortedKeys(legs)}); err != nil {
		return 0
	}
	for _, g := range groups {
		for pos, l := range g.Legs {
			for _, v := range vs {
				if !contains(v.Legs, l.EntityID) || !contains(v.Owners, g.OwnerEntityID) || l.Programme == v.Programme {
					continue
				}
				if err = redstore.SetProgramme(ctx, sp, g.ID, pos, v.Programme); err != nil {
					return n
				}
				n++
			}
		}
	}
	return n
}

// shadow compares what the groups model would do with the services as the legacy round left them, and writes the
// records when they differ from the ones written last. It runs after the commit and only logs.
func (e *Engine) shadow(ctx context.Context, snap Snapshot) (written int) {
	recs, err := e.shadowRecords(ctx, snap)
	if err != nil {
		e.log().Warn("correlation: shadow comparison failed", "error", err.Error())
		return 0
	}
	key := recordsKey(recs)
	if key == e.lastShadow {
		return 0
	}
	if err := redstore.WriteShadow(ctx, e.Pool, recs); err != nil {
		e.log().Warn("correlation: shadow records not written", "error", err.Error())
		return 0
	}
	e.lastShadow = key
	return len(recs)
}

func (e *Engine) shadowRecords(ctx context.Context, snap Snapshot) (recs []redgroup.ShadowRecord, err error) {
	tx, err := e.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	stored, err := loadServices(ctx, tx)
	if err != nil {
		return nil, err
	}
	groups, err := redstore.Load(ctx, tx, redstore.Filter{})
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	snap.Model = modelGroups
	snap.Services = stored
	out := Run(snap)
	return shadowRecords(e.Clock.Now(), snap, groups, stored, out.Plan), nil
}

// Compute runs the pure computation on the stored state without writing
// anything. The identity and override lists, the unbound-keys list and the explanation read it. It runs the model
// the round applies (groups in groups; legacy in legacy and shadow, where the legacy result is the applied one), so
// that these views describe the services the Services list shows (an internal note that is not part of this repository).
func (e *Engine) Compute(ctx context.Context) (Snapshot, Output, error) {
	tx, err := e.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return Snapshot{}, Output{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	snap, err := loadSnapshot(ctx, tx)
	if err != nil {
		return Snapshot{}, Output{}, err
	}
	snap.Limits = e.Limits
	snap.NoNameTwin = e.nameJoinOff(ctx)
	snap.NoHostForms = e.hostFormsOff(ctx)
	snap.NoProgrammeSplit, snap.NoFallbackNames = e.programmeSplitOff(ctx), e.fallbackNamesOff(ctx)
	snap.NoSafePairing = e.genericNameJoinOff(ctx)
	e.attachHosts(&snap)
	if e.model(ctx) == modelGroups {
		snap.Model = modelGroups
	}
	return snap, e.compute(snap, false), nil
}

// Identities returns the identity of every service (ServiceIdentities), computed on the stored state and kept until the inputs of the
// correlation change (the same fingerprint the run uses, with the model, the switches and the DNS digest).
func (e *Engine) Identities(ctx context.Context) ([]ServiceIdentity, error) {
	ids, _, err := e.computed(ctx)
	return ids, err
}

// OverrideResults says what became of each programme override in a run on the stored state (by override ID), computed with the identities
// and cached with them.
func (e *Engine) OverrideResults(ctx context.Context) (map[string]OverrideResult, error) {
	_, ov, err := e.computed(ctx)
	return ov, err
}

// computed is the run on the stored state that the identity list and the override list read, cached by the fingerprint of the stored
// inputs and of the settings.
func (e *Engine) computed(ctx context.Context) ([]ServiceIdentity, map[string]OverrideResult, error) {
	fp, err := fingerprint(ctx, e.Pool)
	if err != nil {
		return nil, nil, err
	}
	fp += "|" + e.model(ctx) + "|" + fmt.Sprint(e.nameJoinOff(ctx), e.hostFormsOff(ctx), e.programmeSplitOff(ctx), e.fallbackNamesOff(ctx), e.genericNameJoinOff(ctx))
	if e.Hosts != nil {
		fp += "|dns:" + hostid.Digest(e.Hosts.Table(), e.getRel())
	}
	e.idMu.Lock()
	defer e.idMu.Unlock()
	if e.idCache != nil && e.idFP == fp {
		return e.idCache, e.ovCache, nil
	}
	snap, out, err := e.Compute(ctx)
	if err != nil {
		return nil, nil, err
	}
	e.idCache, e.idFP, e.ovCache = ServiceIdentities(snap, out), fp, out.Services.OverrideResults
	if e.idCache == nil {
		e.idCache = []ServiceIdentity{}
	}
	if e.ovCache == nil {
		e.ovCache = map[string]OverrideResult{}
	}
	return e.idCache, e.ovCache, nil
}

// attachHosts tells the resolver which names the snapshot uses and puts its table, as it is now, into the snapshot. It never waits
// for a lookup: a name asked for the first time is "pending" in this run and resolved when the answer arrives (OnChange then triggers
// the next run).
func (e *Engine) attachHosts(snap *Snapshot) {
	if e.Hosts == nil {
		return
	}
	e.Hosts.Observe(HostNames(*snap))
	snap.Hosts = e.Hosts.Table()
}
