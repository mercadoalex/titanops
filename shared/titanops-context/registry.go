package observe

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Registry holds named Sources and Enrichers. Safe for concurrent use.
type Registry struct {
	mu        sync.RWMutex
	sources   map[string]Source
	enrichers map[string]Enricher
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{sources: map[string]Source{}, enrichers: map[string]Enricher{}}
}

// ErrDuplicate is returned when a name is registered twice.
var ErrDuplicate = errors.New("name already registered")

// ErrNotFound is returned for an unknown name.
var ErrNotFound = errors.New("not registered")

func (r *Registry) RegisterSource(s Source) error {
	if s == nil || s.Name() == "" {
		return errors.New("source needs a name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sources[s.Name()]; ok {
		return fmt.Errorf("source %q: %w", s.Name(), ErrDuplicate)
	}
	r.sources[s.Name()] = s
	return nil
}

// RegisterEnricher registers e wrapped in Guard(e, maxAge) so callers always get graded answers.
func (r *Registry) RegisterEnricher(e Enricher, maxAge time.Duration) error {
	if e == nil || e.Name() == "" {
		return errors.New("enricher needs a name")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.enrichers[e.Name()]; ok {
		return fmt.Errorf("enricher %q: %w", e.Name(), ErrDuplicate)
	}
	r.enrichers[e.Name()] = Guard(e, maxAge)
	return nil
}

func (r *Registry) Source(name string) (Source, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if s, ok := r.sources[name]; ok {
		return s, nil
	}
	return nil, fmt.Errorf("source %q: %w", name, ErrNotFound)
}

func (r *Registry) Enricher(name string) (Enricher, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.enrichers[name]; ok {
		return e, nil
	}
	return nil, fmt.Errorf("enricher %q: %w", name, ErrNotFound)
}

func (r *Registry) SourceNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return sortedKeys(r.sources)
}

func (r *Registry) EnricherNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return sortedKeys(r.enrichers)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
