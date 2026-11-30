package appsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Which redundancy model the monitor runs (docs/REDUNDANCY_DESIGN.md section 3, docs/REDUNDANCY_REBUILD.md A.6).
const (
	// ModelLegacy is the flat per-hop roles and the edge-based membership, exactly as before the rebuild.
	ModelLegacy = "legacy"
	// ModelShadow computes the group model next to the legacy one, shows nothing and records the difference.
	ModelShadow = "shadow"
	// ModelGroups serves the redundancy-group model. It is the default: a new installation runs the model the lab has run
	// since 2026-11-11 without anyone having to save it (an internal note that is not part of this repository: a fresh k3s install
	// ran legacy because the setting was never saved and drew the same devices differently).
	ModelGroups = "groups"

	redundancyModelKey = "redundancy_model"

	// defaultFastLoopSeconds is the period of the fast redundancy state loop when the setting says 0.
	defaultFastLoopSeconds = 30
	// MinFastLoopSeconds and MaxFastLoopSeconds bound FastLoopSeconds (0 is read as the default).
	MinFastLoopSeconds = 10
	MaxFastLoopSeconds = 300
)

// RedundancyModel is the setting "redundancy_model": which model the redundancy subsystem runs and how often the
// fast state loop reads the device. The three booleans are independent switches of the follow-up work packages
// (docs/REDUNDANCY_DELTAS.md 2.6); all default to false, none is validated, and a stored value without the keys reads
// false. With all three false the behaviour is unchanged.
type RedundancyModel struct {
	Model           string `json:"model"`           // legacy | shadow | groups
	FastLoopSeconds int    `json:"fastLoopSeconds"` // 10..300; 0 is read as 30

	StatusAlarms  bool `json:"statusAlarms"`  // WP11: read Status?openAlarms=FromLevel and merge it with the open set
	SpliceMonitor bool `json:"spliceMonitor"` // WP12: discover splice channels and poll DpiStatus
	CatalogueV2   bool `json:"catalogueV2"`   // WP10: classify alarms by (app, id) with the new table

	// PairNameJoinOff is the kill switch of the pair name join (docs/DESIGN_PAIR_NAME_JOIN.md): the correlation joins
	// the services of the two devices of an HA pair that have the same name and the same input. The join is ON by
	// default, so the switch reads "off": true turns the rule off at the next correlation run (within the cache TTL), a
	// stored value without the key leaves it on. Turning it off splits the joined services again, the way every twin
	// split goes. It is independent of Model: the rule runs in the legacy, shadow and groups models alike.
	PairNameJoinOff bool `json:"pairNameJoinOff"`

	// HostFormsOff is the kill switch of the host identity of the correlation keys (docs/DESIGN_PATH_PAIR_ROBUST.md section 6): a host
	// name in a key stands for the addresses of the devices it is registered under or that DNS resolved it to, and loopback hosts and port
	// 0 are no cross-device keys. It is ON by default, so the switch reads "off": true makes keys match as stored, text against text, at the
	// next correlation run; a stored value without the key leaves the host identity on. A PUT without the key keeps the stored value.
	HostFormsOff bool `json:"hostFormsOff"`

	// ProgrammeSplitOff is the kill switch of the programme-level services (docs/DESIGN_PROGRAMME_LEVEL.md): one input service that fans out
	// into differently named processing services is one service per programme (the input and its source TS are shared members and join
	// none to another). ON by default, so it reads "off": true makes a fan-out one service again at the next run of the Syncers and the
	// correlation engine. A PUT without the key keeps the stored value.
	ProgrammeSplitOff bool `json:"programmeSplitOff"`
	// FallbackNamesOff is the kill switch of the fallback names: a service whose name is generic ("Program 3847", "Service 1") or missing is
	// called "<name> @ <source>". ON by default (reads "off"); a PUT without the key keeps the stored value.
	FallbackNamesOff bool `json:"fallbackNamesOff"`
	// GenericNameJoinOff is the kill switch of the safe pairing of the services of a linked stream (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P1): a
	// service id pairs two services only when it is unique among the services of the stream on both sides, a name only when it is not generic
	// ("Program 3847") and not shared by several services; what cannot be paired that way stays unpaired and Explain says why. ON by default
	// (reads "off"): true pairs by any matching name or id again at the next run. A PUT without the key keeps the stored value.
	GenericNameJoinOff bool `json:"genericNameJoinOff"`
}

// DefaultRedundancyModel is what applies until an administrator saves another: the groups model. An installation that saved
// a value keeps it; legacy and shadow stay available through the API.
func DefaultRedundancyModel() RedundancyModel {
	return RedundancyModel{Model: ModelGroups, FastLoopSeconds: defaultFastLoopSeconds, StatusAlarms: false, SpliceMonitor: false, CatalogueV2: false}
}

// Validate reports the first thing wrong with the setting.
func (m RedundancyModel) Validate() error {
	switch m.Model {
	case ModelLegacy, ModelShadow, ModelGroups:
	default:
		return errors.New(`model must be "legacy", "shadow" or "groups"`)
	}
	if m.FastLoopSeconds != 0 && (m.FastLoopSeconds < MinFastLoopSeconds || m.FastLoopSeconds > MaxFastLoopSeconds) {
		return fmt.Errorf("fastLoopSeconds must be 0 or between %d and %d", MinFastLoopSeconds, MaxFastLoopSeconds)
	}
	return nil
}

// FastEvery is the period of the fast state loop; 0 means 30 s.
func (m RedundancyModel) FastEvery() time.Duration {
	if m.FastLoopSeconds <= 0 {
		return defaultFastLoopSeconds * time.Second
	}
	return time.Duration(m.FastLoopSeconds) * time.Second
}

// RedundancyModel returns the setting in force. A stored value that no longer validates is ignored in favour of the
// default.
func (s *Store) RedundancyModel(ctx context.Context) (RedundancyModel, Meta, error) {
	var raw []byte
	var at time.Time
	var by string
	err := s.Pool.QueryRow(ctx, `SELECT value, updated_at, updated_by FROM app_setting WHERE key = $1`, redundancyModelKey).Scan(&raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultRedundancyModel(), Meta{}, nil
	}
	if err != nil {
		return DefaultRedundancyModel(), Meta{}, err
	}
	v := DefaultRedundancyModel()
	if json.Unmarshal(raw, &v) != nil || v.Validate() != nil {
		return DefaultRedundancyModel(), Meta{}, nil
	}
	return v, Meta{UpdatedAt: &at, UpdatedBy: by, Custom: true}, nil
}

// SetRedundancyModel stores the setting.
func (s *Store) SetRedundancyModel(ctx context.Context, v RedundancyModel, by string) error {
	if err := v.Validate(); err != nil {
		return err
	}
	raw, _ := json.Marshal(v)
	_, err := s.Pool.Exec(ctx, `INSERT INTO app_setting (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, redundancyModelKey, raw, by)
	return err
}

// RedundancyModelCacheTTL is how long a loop remembers the setting. A change reaches every process within this time;
// the process that serves the PUT sees it at once.
const RedundancyModelCacheTTL = 5 * time.Second

// RedundancyModelCache remembers the setting for a few seconds so that the engine loops and the HTTP handlers do not
// read the database per service. A nil cache, or one without a store, answers with the default.
type RedundancyModelCache struct {
	Store *Store
	// TTL defaults to RedundancyModelCacheTTL.
	TTL time.Duration
	// Now is for tests; it defaults to time.Now.
	Now func() time.Time

	mu   sync.Mutex
	val  RedundancyModel
	at   time.Time
	have bool
	// fixed is the answer of a cache made by FixedRedundancyModel; nil reads the store.
	fixed *RedundancyModel
}

// FixedRedundancyModel is a cache that always answers v and never reads a database: for tests and tools that need a given
// model whatever the default is.
func FixedRedundancyModel(v RedundancyModel) *RedundancyModelCache {
	return &RedundancyModelCache{fixed: &v}
}

// Get returns the setting in force. When it cannot be read it keeps answering with the last good value (the default
// before the first read) and tries again after the TTL.
func (c *RedundancyModelCache) Get(ctx context.Context) RedundancyModel {
	if c != nil && c.fixed != nil {
		return *c.fixed
	}
	if c == nil || c.Store == nil {
		return DefaultRedundancyModel()
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	ttl := c.TTL
	if ttl <= 0 {
		ttl = RedundancyModelCacheTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.have && now().Sub(c.at) < ttl {
		return c.val
	}
	v, _, err := c.Store.RedundancyModel(ctx)
	if err == nil {
		c.val = v
	} else if !c.have {
		c.val = DefaultRedundancyModel()
	}
	c.have, c.at = true, now()
	return c.val
}

// Model returns the model in force: legacy, shadow or groups.
func (c *RedundancyModelCache) Model(ctx context.Context) string { return c.Get(ctx).Model }

// Invalidate makes the next Get read the database.
func (c *RedundancyModelCache) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.have = false
	c.mu.Unlock()
}

type redundancyModelBody struct {
	RedundancyModel
	Meta
	Defaults RedundancyModel `json:"defaults"`
}

func (h *Handlers) respondRedundancyModel(w http.ResponseWriter, r *http.Request) {
	v, m, err := h.Store.RedundancyModel(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, redundancyModelBody{RedundancyModel: v, Meta: m, Defaults: DefaultRedundancyModel()})
}

func (h *Handlers) getRedundancyModel(w http.ResponseWriter, r *http.Request) {
	h.respondRedundancyModel(w, r)
}

// redundancyModelPut is the body of the PUT. The setting is replaced as a whole, except the kill switch of the pair name join:
// it is on by default and an operator who switched it off must not switch it on again by sending the ordinary body of a
// rollout step, so a body without the key keeps the stored value (an internal note that is not part of this repository M2).
type redundancyModelPut struct {
	Model           string `json:"model"`
	FastLoopSeconds int    `json:"fastLoopSeconds"`
	StatusAlarms    bool   `json:"statusAlarms"`
	SpliceMonitor   bool   `json:"spliceMonitor"`
	CatalogueV2     bool   `json:"catalogueV2"`
	PairNameJoinOff *bool  `json:"pairNameJoinOff"`
	HostFormsOff    *bool  `json:"hostFormsOff"`

	ProgrammeSplitOff  *bool `json:"programmeSplitOff"`
	FallbackNamesOff   *bool `json:"fallbackNamesOff"`
	GenericNameJoinOff *bool `json:"genericNameJoinOff"`
}

func (h *Handlers) putRedundancyModel(w http.ResponseWriter, r *http.Request) {
	var body redundancyModelPut
	if !httpx.Decode(w, r, &body) {
		return
	}
	req := RedundancyModel{Model: body.Model, FastLoopSeconds: body.FastLoopSeconds, StatusAlarms: body.StatusAlarms,
		SpliceMonitor: body.SpliceMonitor, CatalogueV2: body.CatalogueV2}
	if err := req.Validate(); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	before, _, err := h.Store.RedundancyModel(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the settings")
		return
	}
	req.PairNameJoinOff, req.HostFormsOff = before.PairNameJoinOff, before.HostFormsOff
	req.ProgrammeSplitOff, req.FallbackNamesOff = before.ProgrammeSplitOff, before.FallbackNamesOff
	if body.ProgrammeSplitOff != nil {
		req.ProgrammeSplitOff = *body.ProgrammeSplitOff
	}
	if body.FallbackNamesOff != nil {
		req.FallbackNamesOff = *body.FallbackNamesOff
	}
	req.GenericNameJoinOff = before.GenericNameJoinOff
	if body.GenericNameJoinOff != nil {
		req.GenericNameJoinOff = *body.GenericNameJoinOff
	}
	if body.PairNameJoinOff != nil {
		req.PairNameJoinOff = *body.PairNameJoinOff
	}
	if body.HostFormsOff != nil {
		req.HostFormsOff = *body.HostFormsOff
	}
	p := auth.PrincipalFrom(r.Context())
	actor := "system"
	if p != nil {
		actor = p.Username
	}
	if err := h.Store.SetRedundancyModel(r.Context(), req, actor); err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not store the settings")
		return
	}
	h.RedundancyModelCache.Invalidate()
	h.Auth.Audit(r.Context(), p, "settings.redundancy_model.update", "app_setting:redundancy_model", before, req)
	h.respondRedundancyModel(w, r)
}
