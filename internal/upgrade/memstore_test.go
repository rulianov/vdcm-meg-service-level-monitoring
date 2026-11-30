package upgrade

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// memStore is an in-memory Store for the engine tests (the PostgreSQL one is covered by
// store_integration_test.go).
type memStore struct {
	mu       sync.Mutex
	n        int
	pkgs     map[string]Package
	jobs     map[string]*memJob
	backups  map[string]Backup
	contents map[string][]byte
}

type memJob struct {
	job    Job
	runs   map[string]TargetRun
	cancel bool
	mute   bool
	win    string
	owner  string
	until  time.Time
	events []Event
}

func newMemStore() *memStore {
	return &memStore{pkgs: map[string]Package{}, jobs: map[string]*memJob{}, backups: map[string]Backup{}, contents: map[string][]byte{}}
}

func (m *memStore) id() string { m.n++; return fmt.Sprintf("00000000-0000-0000-0000-%012d", m.n) }

func (m *memStore) inUse(id string) []string {
	var out []string
	for _, j := range m.jobs {
		if j.job.PackageID == id && !j.job.State.Final() {
			out = append(out, j.job.ID)
		}
	}
	return out
}

func (m *memStore) CreatePackage(_ context.Context, p Package) (Package, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.ID, p.State, p.CreatedAt = m.id(), PackageUploading, time.Now()
	m.pkgs[p.ID] = p
	return p, nil
}

func (m *memStore) Package(_ context.Context, id string) (Package, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pkgs[id]
	if !ok {
		return p, ErrNotFound
	}
	p.InUse = m.inUse(id)
	return p, nil
}

func (m *memStore) Packages(context.Context) ([]Package, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Package{}
	for _, p := range m.pkgs {
		p.InUse = m.inUse(p.ID)
		out = append(out, p)
	}
	return out, nil
}

func (m *memStore) SavePackage(_ context.Context, p Package) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.pkgs[p.ID]
	old.Received, old.SHA256, old.State, old.Error, old.CompletedAt = p.Received, p.SHA256, p.State, p.Error, p.CompletedAt
	m.pkgs[p.ID] = old
	return nil
}

func (m *memStore) DeletePackage(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.pkgs[id]; !ok {
		return ErrNotFound
	}
	for _, j := range m.jobs {
		if j.job.PackageID == id {
			return ErrConflict
		}
	}
	delete(m.pkgs, id)
	return nil
}

func (m *memStore) CreateJob(_ context.Context, j Job) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j.ID, j.CreatedAt = m.id(), time.Now()
	j.Targets = append([]Target(nil), j.Targets...)
	m.jobs[j.ID] = &memJob{job: j, runs: map[string]TargetRun{}}
	return j, nil
}

func (m *memStore) get(id string) (*memJob, error) {
	j, ok := m.jobs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return j, nil
}

func (m *memStore) Job(_ context.Context, id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, err := m.get(id)
	if err != nil {
		return Job{}, err
	}
	out := j.job
	out.Targets = append([]Target(nil), j.job.Targets...)
	return out, nil
}

func (m *memStore) Jobs(ctx context.Context, vdcmID string, _ int) ([]Job, error) {
	m.mu.Lock()
	ids := []string{}
	for id, j := range m.jobs {
		for _, t := range j.job.Targets {
			if vdcmID == "" || t.VDCMID == vdcmID {
				ids = append(ids, id)
				break
			}
		}
	}
	m.mu.Unlock()
	sort.Strings(ids)
	out := []Job{}
	for _, id := range ids {
		j, _ := m.Job(ctx, id)
		out = append(out, j)
	}
	return out, nil
}

func (m *memStore) SaveJob(_ context.Context, j Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(j.ID)
	if err != nil {
		return err
	}
	targets := mj.job.Targets
	mj.job = j
	mj.job.Package = nil
	mj.job.Targets = targets
	return nil
}

func (m *memStore) SaveTarget(_ context.Context, jobID string, t Target) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(jobID)
	if err != nil {
		return err
	}
	for i := range mj.job.Targets {
		if mj.job.Targets[i].VDCMID == t.VDCMID {
			mj.job.Targets[i] = t
		}
	}
	return nil
}

func (m *memStore) TargetRun(_ context.Context, jobID, vdcmID string) (TargetRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(jobID)
	if err != nil {
		return TargetRun{}, err
	}
	return mj.runs[vdcmID], nil
}

func (m *memStore) SaveTargetRun(_ context.Context, jobID, vdcmID string, r TargetRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(jobID)
	if err != nil {
		return err
	}
	mj.runs[vdcmID] = r
	return nil
}

func (m *memStore) RequestCancel(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(id)
	if err == nil {
		mj.cancel = true
	}
	return err
}

func (m *memStore) CancelRequested(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(id)
	if err != nil {
		return false, err
	}
	return mj.cancel, nil
}

func (m *memStore) OpenJobsOf(_ context.Context, vdcmID, except string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, j := range m.jobs {
		if id == except || (j.job.State != JobScheduled && j.job.State != JobRunning && j.job.State != JobPaused) {
			continue
		}
		for _, t := range j.job.Targets {
			if t.VDCMID == vdcmID {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func (m *memStore) Claim(_ context.Context, owner string, now time.Time, lease time.Duration) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for id, j := range m.jobs {
		due := j.job.State == JobRunning || (j.job.State == JobScheduled && j.job.StartAt != nil && !j.job.StartAt.After(now))
		free := j.owner == owner || j.until.IsZero() || j.until.Before(now)
		if due && free {
			if j.job.State == JobScheduled {
				j.job.State = JobRunning
			}
			j.owner, j.until = owner, now.Add(lease)
			out = append(out, id)
		}
	}
	return out, nil
}

func (m *memStore) Renew(_ context.Context, id, owner string, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(id)
	if err != nil || mj.owner != owner {
		return false, err
	}
	mj.until = until
	return true, nil
}

func (m *memStore) Release(_ context.Context, id, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mj, err := m.get(id); err == nil && mj.owner == owner {
		mj.owner, mj.until = "", time.Time{}
	}
	return nil
}

func (m *memStore) Mute(_ context.Context, id string) (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(id)
	if err != nil {
		return false, "", err
	}
	return mj.mute, mj.win, nil
}

func (m *memStore) SaveMute(_ context.Context, id string, mute bool, win string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(id)
	if err == nil {
		mj.mute, mj.win = mute, win
	}
	return err
}

func (m *memStore) SaveBackup(_ context.Context, b Backup, content []byte, _ int) (Backup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.ID, b.CreatedAt = m.id(), time.Now()
	m.backups[b.ID] = b
	m.contents[b.ID] = append([]byte(nil), content...)
	return b, nil
}

func (m *memStore) Backup(_ context.Context, id string) (Backup, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.backups[id]
	if !ok {
		return b, nil, ErrNotFound
	}
	return b, m.contents[id], nil
}

func (m *memStore) Backups(_ context.Context, vdcmID string, _ int) ([]Backup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Backup{}
	for _, b := range m.backups {
		if vdcmID == "" || b.VDCMID == vdcmID {
			out = append(out, b)
		}
	}
	return out, nil
}

func (m *memStore) AddEvent(_ context.Context, jobID string, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(jobID)
	if err == nil {
		mj.events = append(mj.events, e)
	}
	return err
}

func (m *memStore) Events(_ context.Context, jobID string, _ int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, err := m.get(jobID)
	if err != nil {
		return nil, err
	}
	return append([]Event(nil), mj.events...), nil
}
