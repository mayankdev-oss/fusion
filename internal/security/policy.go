package security

import (
	"fmt"

	"github.com/mayankdev-oss/fusion/internal/model"
)

// Scope identifies an authorization gate for provider content (PRD §3, TRD §8).
type Scope string

const (
	ScopeCollect        Scope = "collect"
	ScopeDisplay        Scope = "display"
	ScopeCache          Scope = "cache"
	ScopeInferenceLocal Scope = "inference_local"
	ScopeInferenceGroq  Scope = "inference_groq"
	ScopeExport         Scope = "export"
)

// DemoPermissionScope grants all scopes for synthetic fixture / demo data (BR-9).
func DemoPermissionScope() model.PermissionScope {
	return model.PermissionScope{
		Collect:        true,
		Display:        true,
		Cache:          true,
		InferenceLocal: true,
		InferenceGroq:  true,
		Export:         true,
		Notes:          "synthetic demo fixture (always permitted)",
	}
}

// DefaultLivePermissionScope returns the conservative local-first default scope for live providers:
// local collection, display, local inference, and export are allowed; raw caching and
// onward transmission to Groq cloud inference are denied unless explicitly authorized.
func DefaultLivePermissionScope() model.PermissionScope {
	return model.PermissionScope{
		Collect:        true,
		Display:        true,
		Cache:          false,
		InferenceLocal: true,
		InferenceGroq:  false,
		Export:         true,
		Notes:          "default local-first scope (no raw cache, no cloud inference egress)",
	}
}

// StrictPermissionScope denies all scopes until explicit rights are configured.
func StrictPermissionScope() model.PermissionScope {
	return model.PermissionScope{
		Notes: "explicit authorization required",
	}
}

// Policy enforces per-provider authorization checks across all scopes.
// When Demo is true (or for demo Source records), all scopes are permitted.
type Policy struct {
	demo      bool
	overrides map[model.Provider]model.PermissionScope
	fallback  model.PermissionScope
}

// NewPolicy constructs a Policy using explicit per-provider overrides on top of
// DefaultLivePermissionScope(). When demo is true, all scopes are allowed.
func NewPolicy(overrides map[model.Provider]model.PermissionScope, demo bool) *Policy {
	copied := make(map[model.Provider]model.PermissionScope, len(overrides))
	for k, v := range overrides {
		copied[k] = v
	}
	return &Policy{
		demo:      demo,
		overrides: copied,
		fallback:  DefaultLivePermissionScope(),
	}
}

// NewStrictPolicy constructs a fail-closed Policy where unconfigured live providers
// are denied all scopes until explicitly authorized in overrides.
func NewStrictPolicy(overrides map[model.Provider]model.PermissionScope, demo bool) *Policy {
	copied := make(map[model.Provider]model.PermissionScope, len(overrides))
	for k, v := range overrides {
		copied[k] = v
	}
	return &Policy{
		demo:      demo,
		overrides: copied,
		fallback:  StrictPermissionScope(),
	}
}

// DefaultPolicy returns a local-first default Policy for live operation.
func DefaultPolicy() *Policy {
	return NewPolicy(nil, false)
}

// ScopeFor returns the effective PermissionScope for provider.
func (p *Policy) ScopeFor(provider model.Provider) model.PermissionScope {
	if p == nil {
		return DefaultLivePermissionScope()
	}
	if p.demo {
		return DemoPermissionScope()
	}
	if s, ok := p.overrides[provider]; ok {
		return s
	}
	return p.fallback
}

// Allowed reports whether provider is authorized for scope.
func (p *Policy) Allowed(provider model.Provider, scope Scope) bool {
	return scopeAllowed(p.ScopeFor(provider), scope)
}

// AllowedForSource reports whether src is authorized for scope.
// Demo fixture sources are always permitted for all scopes.
func (p *Policy) AllowedForSource(src model.Source, scope Scope) bool {
	if src.IsDemo || (p != nil && p.demo) {
		return true
	}
	if !scopeAllowed(src.PermissionScope, scope) {
		return false
	}
	return p.Allowed(src.Provider, scope)
}

// Check returns nil if provider is authorized for scope, or a descriptive error otherwise.
func (p *Policy) Check(provider model.Provider, scope Scope) error {
	if p.Allowed(provider, scope) {
		return nil
	}
	return fmt.Errorf("permission denied: provider %q is not authorized for scope %q", provider, scope)
}

func scopeAllowed(ps model.PermissionScope, scope Scope) bool {
	switch scope {
	case ScopeCollect:
		return ps.Collect
	case ScopeDisplay:
		return ps.Display
	case ScopeCache:
		return ps.Cache
	case ScopeInferenceLocal:
		return ps.InferenceLocal
	case ScopeInferenceGroq:
		return ps.InferenceGroq
	case ScopeExport:
		return ps.Export
	default:
		return false
	}
}
