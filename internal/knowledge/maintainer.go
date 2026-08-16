package knowledge

import (
	"context"
	"sync"

	plog "pegasus/internal/log"
)

// Maintainer runs memory consolidation-maintenance in the background. It fires
// on a single condition: AMOUNT. Whenever Notify() is called (e.g. after a task
// consolidates new memories) and the store has grown to CountThreshold records,
// a maintenance pass runs.
//
// Time is intentionally NOT a trigger: an agent's runs are not continuous, so
// wall-clock elapsed is not a meaningful signal — only how much memory has
// accumulated matters. Records still decay along the Ebbinghaus curve based on
// their own last-used timestamps; that decay is applied whenever a pass runs.
//
// Runs never overlap. It is safe to Notify() from request handlers.
type Maintainer struct {
	store          Store
	cons           *Consolidator
	log            *plog.Logger
	cfg            MaintainConfig
	countThreshold int

	trigger chan struct{}
	mu      sync.Mutex
	running bool

	// OnMaintain, if set, is called after each maintenance run (for observability).
	OnMaintain func(MaintainResult)
}

// MaintainerConfig configures the background maintainer.
type MaintainerConfig struct {
	CountThreshold int // amount-based trigger: run once total records reach this
	PerCategoryCap int // capacity per category before compression
}

// NewMaintainer builds a background maintainer.
func NewMaintainer(store Store, cons *Consolidator, logger *plog.Logger, cfg MaintainerConfig) *Maintainer {
	if cfg.CountThreshold <= 0 {
		cfg.CountThreshold = 100
	}
	if cfg.PerCategoryCap <= 0 {
		cfg.PerCategoryCap = 50
	}
	return &Maintainer{
		store:          store,
		cons:           cons,
		log:            logger.Component("maintainer"),
		cfg:            MaintainConfig{PerCategoryCap: cfg.PerCategoryCap},
		countThreshold: cfg.CountThreshold,
		trigger:        make(chan struct{}, 1),
	}
}

// Start launches the background loop; it stops when ctx is cancelled. The loop
// is purely event-driven on Notify() — it does no time-based polling.
func (m *Maintainer) Start(ctx context.Context) {
	go func() {
		m.log.Info("memory maintainer started", "trigger", "amount", "count_threshold", m.countThreshold)
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.trigger:
				if m.overThreshold(ctx) {
					m.run(ctx)
				}
			}
		}
	}()
}

// Notify asks the maintainer to check the amount trigger (non-blocking).
func (m *Maintainer) Notify() {
	select {
	case m.trigger <- struct{}{}:
	default: // a check is already pending
	}
}

func (m *Maintainer) overThreshold(ctx context.Context) bool {
	records, err := m.store.All(ctx)
	if err != nil {
		return false
	}
	return len(records) >= m.countThreshold
}

// run executes one maintenance pass unless another is in progress.
func (m *Maintainer) run(ctx context.Context) {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()

	res, err := m.cons.Maintain(ctx, m.cfg)
	if err != nil {
		m.log.Warn("maintenance failed", "err", err)
		return
	}
	m.log.Debug("maintenance pass", "forgotten", res.Forgotten, "compressed", res.Compressed, "scanned", res.Scanned)
	if m.OnMaintain != nil {
		m.OnMaintain(res)
	}
}
