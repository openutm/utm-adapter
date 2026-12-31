package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type apiPage struct {
	Count   int               `json:"count"`
	Results []json.RawMessage `json:"results"`
	Next    *string           `json:"next"`
	Links   struct {
		Next *string `json:"next"`
	} `json:"links"`
}

func (b *Blender) captureDocuments(ctx context.Context, r *Records) error {
	// Flight Blender defaults to a two-day window. Explicit dates are required
	// to archive historical declarations, and count (not next) drives paging.
	for page := 1; page <= 10000; page++ {
		raw, err := b.request(ctx, "GET", fmt.Sprintf("/flight_declaration_ops/flight_declaration?start_date=1970-01-01&end_date=9999-12-31&page_size=100&page=%d", page), nil, true)
		if err != nil {
			return err
		}
		var p apiPage
		if err = json.Unmarshal(raw, &p); err != nil || p.Results == nil {
			return fmt.Errorf("invalid declaration page")
		}
		for _, d := range p.Results {
			var id struct {
				ID string `json:"id"`
			}
			if err = json.Unmarshal(d, &id); err != nil {
				return err
			}
			if err = r.capture(b.config.BaseURL, "declaration", id.ID, d); err != nil {
				return err
			}
		}
		if page*100 >= p.Count {
			return nil
		}
		if len(p.Results) == 0 {
			return fmt.Errorf("incomplete declaration pagination")
		}
	}
	return fmt.Errorf("declaration pagination limit exceeded")
}

type RegistryEntity struct {
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}
type Fleet struct {
	Aircraft   []RegistryEntity `json:"aircraft"`
	Pilots     []RegistryEntity `json:"pilots"`
	Operations []RegistryEntity `json:"operations"`
}
type Aerobridge struct {
	client  *Blender
	enabled bool
}

func NewAerobridge(c Config) *Aerobridge {
	return &Aerobridge{client: NewBlender(Config{BaseURL: c.AerobridgeURL, AuthMode: "bearer", Token: c.AerobridgeToken}), enabled: c.AerobridgeEnabled}
}
func (a *Aerobridge) list(ctx context.Context, path string) ([]RegistryEntity, error) {
	out := []RegistryEntity{}
	err := a.visit(ctx, path, func(item RegistryEntity) bool {
		out = append(out, item)
		return false
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (a *Aerobridge) find(ctx context.Context, path string, match func(RegistryEntity) bool) (RegistryEntity, error) {
	var found RegistryEntity
	err := a.visit(ctx, path, func(item RegistryEntity) bool {
		if !match(item) {
			return false
		}
		found = item
		return true
	})
	return found, err
}

func (a *Aerobridge) visit(ctx context.Context, path string, visit func(RegistryEntity) bool) error {
	// Never follow an API-supplied URL with the registry bearer credential.
	sep := "?"
	if containsQuery(path) {
		sep = "&"
	}
	for page := 1; page <= 10000; page++ {
		raw, err := a.request(ctx, "GET", fmt.Sprintf("%s%spage=%d", path, sep, page), nil, true)
		if err != nil {
			return fmt.Errorf("Aerobridge: %w", err)
		}
		var items []json.RawMessage
		var p apiPage
		if err = json.Unmarshal(raw, &items); err != nil {
			if err = json.Unmarshal(raw, &p); err != nil || p.Results == nil {
				return fmt.Errorf("invalid Aerobridge collection")
			}
			items = p.Results
		}
		for _, d := range items {
			var id struct {
				ID string `json:"id"`
			}
			if err = json.Unmarshal(d, &id); err != nil || !validUUID(id.ID) {
				return fmt.Errorf("invalid Aerobridge entity ID")
			}
			if visit(RegistryEntity{ID: id.ID, Data: d}) {
				return nil
			}
		}
		next := p.Next
		if next == nil {
			next = p.Links.Next
		}
		if next == nil || *next == "" {
			return nil
		}
		if len(items) == 0 {
			return fmt.Errorf("incomplete Aerobridge pagination")
		}
	}
	return fmt.Errorf("Aerobridge pagination limit exceeded")
}
func containsQuery(s string) bool { u, _ := url.Parse(s); return u != nil && u.RawQuery != "" }
func (a *Aerobridge) Health(ctx context.Context) error {
	_, err := a.list(ctx, "/registry/aircraft/")
	return err
}
func (a *Aerobridge) Fleet(ctx context.Context) (Fleet, error) {
	f := Fleet{}
	var err error
	if f.Aircraft, err = a.list(ctx, "/registry/aircraft/"); err != nil {
		return f, err
	}
	if f.Pilots, err = a.list(ctx, "/registry/pilots/"); err != nil {
		return f, err
	}
	f.Operations, err = a.list(ctx, "/gcs/flight-operations")
	return f, err
}
func (a *Aerobridge) Log(ctx context.Context, b SessionBatch) error {
	// Aerobridge POST has no idempotency key support. Reconcile a stable batch
	// key before each POST, including after an ambiguous network failure.
	end := int64(0)
	if len(b.Samples) > 0 {
		end = b.Samples[len(b.Samples)-1].Sequence
	}
	key := fmt.Sprintf("%s:%d:%d", b.Session.ID, b.Session.Revision, end)
	logs, err := a.list(ctx, "/gcs/flight-logs?operation="+url.QueryEscape(b.Session.Assignment.AerobridgeOperationID))
	if err != nil {
		return err
	}
	for _, entry := range logs {
		var log struct {
			Operation string `json:"operation"`
			Raw       struct {
				Key string `json:"adapterBatchKey"`
			} `json:"raw_log"`
		}
		if err = json.Unmarshal(entry.Data, &log); err != nil {
			return err
		}
		if log.Operation == b.Session.Assignment.AerobridgeOperationID && log.Raw.Key == key {
			return nil
		}
	}
	_, err = a.client.request(ctx, "POST", "/gcs/flight-logs", map[string]any{"operation": b.Session.Assignment.AerobridgeOperationID, "raw_log": map[string]any{"adapterBatchKey": key, "schemaVersion": 1, "batch": b}}, true)
	return err
}
func (s *Service) GetFleet() (Fleet, error) {
	s.mu.Lock()
	c := s.config
	s.mu.Unlock()
	if !c.AerobridgeEnabled {
		return Fleet{}, fmt.Errorf("enable Aerobridge first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestBudget)
	defer cancel()
	return NewAerobridge(c).Fleet(ctx)
}

// aerobridgeError identifies remote failures without exposing response bodies or tokens.
type aerobridgeError struct{ err error }

func (e *aerobridgeError) Error() string { return e.err.Error() }
func (e *aerobridgeError) Unwrap() error { return e.err }
func (a *Aerobridge) request(ctx context.Context, method, path string, payload any, auth bool) ([]byte, error) {
	raw, err := a.client.request(ctx, method, path, payload, auth)
	if err != nil {
		return nil, &aerobridgeError{fmt.Errorf("%s", strings.ReplaceAll(strings.ReplaceAll(err.Error(), "Flight Blender", "Aerobridge"), "flightblender.", "aerobridge."))}
	}
	return raw, nil
}
