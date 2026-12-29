package invest

import (
	"fmt"
	"slices"
	"sync"
)

// Broker sources (roadmap X5, ADR 0001 §4): a broker is a plugin (plugins/ibkr,
// plugins/traderepublic, plugins/equateplus) that contributes a BrokerSource; invest's Bind hands
// them to Module.UseBrokerSources. invest keeps the accounts, events, positions, imports and the IBKR
// connections (ADR 0003 §2: ibkr_connections stays a core table), the ledger, the sync jobs, the
// reconciliation with IBKR's open positions and the routes and RPCs of every import; a source
// brings what is the broker's: the API client of its statements and the reader of what it fetches,
// the reader of its files (statements, or a share plan's), its broker and import-source keys (its
// vocabulary). A broker without an enabled source refuses
// new links and imports (ErrBrokerOff); what was imported stays, and its stored keys show as
// vocabulary orphans while the plugin is off (ADR 0002 §3).

// brokerSources are the contributed sources, by broker; set once in Bind, read by the use cases
// and the jobs.
type brokerSources struct {
	mu  sync.RWMutex
	set bool
	by  map[Broker]BrokerSource
}

// UseBrokerSources hands invest the broker sources the plugins contribute (in Bind). Two sources
// of one broker are a wiring error. Until it is called every broker counts as enabled with no
// source of its own (the module's tests that never bind; Feed and Statement still come from
// there or answer ErrBrokerOff).
func (s *Service) UseBrokerSources(srcs ...BrokerSource) error {
	by := map[Broker]BrokerSource{}
	for _, src := range srcs {
		if src.Broker == "" {
			return fmt.Errorf("invest: a broker source of %q names no broker", src.Unit)
		}
		if src.Plan != nil && src.MatchVest == nil {
			return fmt.Errorf("invest: the broker source of %q reads plan files but matches no vests", src.Unit)
		}
		if src.Feed != nil && src.ReadFeed == nil {
			return fmt.Errorf("invest: the broker source of %q has a feed but no reader of it", src.Unit)
		}
		if prev, ok := by[src.Broker]; ok {
			return fmt.Errorf("invest: broker %q has two sources (%q and %q)", src.Broker, prev.Unit, src.Unit)
		}
		by[src.Broker] = src
	}
	s.brokers.mu.Lock()
	defer s.brokers.mu.Unlock()
	s.brokers.set, s.brokers.by = true, by
	return nil
}

// brokerSource returns the source of b, and whether b's plugin is enabled. Before
// UseBrokerSources every broker is enabled without a source.
func (s *Service) brokerSource(b Broker) (BrokerSource, bool) {
	s.brokers.mu.RLock()
	defer s.brokers.mu.RUnlock()
	if !s.brokers.set {
		return BrokerSource{Broker: b}, true
	}
	src, ok := s.brokers.by[b]
	return src, ok
}

// BrokerEnabled reports whether b's plugin is enabled (the core's "other" broker always is).
func (s *Service) BrokerEnabled(b Broker) bool {
	if b == BrokerOther {
		return true
	}
	_, ok := s.brokerSource(b)
	return ok
}

// EnabledBrokers lists the brokers with an enabled plugin, sorted (nil before UseBrokerSources).
func (s *Service) EnabledBrokers() []Broker {
	s.brokers.mu.RLock()
	defer s.brokers.mu.RUnlock()
	if !s.brokers.set {
		return nil
	}
	out := make([]Broker, 0, len(s.brokers.by))
	for b := range s.brokers.by {
		out = append(out, b)
	}
	slices.Sort(out)
	return out
}

// requireBroker answers ErrBrokerOff unless b's plugin is enabled.
func (s *Service) requireBroker(b Broker) error {
	if !s.BrokerEnabled(b) {
		return fmt.Errorf("%w: %s", ErrBrokerOff, b)
	}
	return nil
}

// statementReader is b's file reader: ErrBrokerOff when its plugin is off or brings none.
func (s *Service) statementReader(b Broker) (StatementReader, error) {
	src, ok := s.brokerSource(b)
	if !ok || src.Statement == nil {
		return nil, fmt.Errorf("%w: %s", ErrBrokerOff, b)
	}
	return src.Statement, nil
}

// planReader is b's reader of plan files: ErrBrokerOff when its plugin is off or brings none.
func (s *Service) planReader(b Broker) (PlanReader, error) {
	src, ok := s.brokerSource(b)
	if !ok || src.Plan == nil {
		return nil, fmt.Errorf("%w: %s", ErrBrokerOff, b)
	}
	return src.Plan, nil
}

// vestMatcher is b's matching of allocations vests with payslip vests: ErrBrokerOff when its plugin
// is off or brings none.
func (s *Service) vestMatcher(b Broker) (VestMatcher, error) {
	src, ok := s.brokerSource(b)
	if !ok || src.MatchVest == nil {
		return nil, fmt.Errorf("%w: %s", ErrBrokerOff, b)
	}
	return src.MatchVest, nil
}

// flexFeed is IBKR's statement feed, nil when the ibkr plugin is off or brings none.
func (s *Service) flexFeed() FlexFetcher {
	src, ok := s.brokerSource(BrokerIBKR)
	if !ok {
		return nil
	}
	return src.Feed
}

// flexReader reads IBKR's statements: the ibkr plugin's reader, nil when the plugin is off or
// brings none.
func (s *Service) flexReader() FeedReader {
	src, ok := s.brokerSource(BrokerIBKR)
	if !ok {
		return nil
	}
	return src.ReadFeed
}
