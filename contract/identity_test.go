package contract

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIdentityHasScope(t *testing.T) {
	id := &Identity{Scopes: []string{"directory.read", "app.write"}}
	assert.True(t, id.HasScope("directory.read"))
	assert.False(t, id.HasScope("directory.write"))
	assert.False(t, id.HasScope(""))
	assert.False(t, (&Identity{}).HasScope("directory.read"))

	var nilID *Identity
	assert.False(t, nilID.HasScope("directory.read"))
}

func TestIdentityHasGroup(t *testing.T) {
	id := &Identity{Groups: []string{"operator", "viewer"}}
	assert.True(t, id.HasGroup("operator"))
	assert.True(t, id.HasGroup("viewer"))
	assert.False(t, id.HasGroup("admin"))
	assert.False(t, id.HasGroup(""))
	assert.False(t, (&Identity{}).HasGroup("operator"))

	var nilID *Identity
	assert.False(t, nilID.HasGroup("operator"))
}

func TestIdentityRequireScopeAndGroup(t *testing.T) {
	granted := &Identity{Scopes: []string{"app.write"}, Groups: []string{"operator"}}

	t.Run("both granted", func(t *testing.T) {
		assert.NoError(t, granted.RequireScopeAndGroup("app.write", "operator"))
	})
	t.Run("missing scope", func(t *testing.T) {
		err := granted.RequireScopeAndGroup("app.read", "operator")
		assert.ErrorIs(t, err, ErrMissingScope)
		assert.False(t, errors.Is(err, ErrMissingGroup))
	})
	t.Run("missing group", func(t *testing.T) {
		err := granted.RequireScopeAndGroup("app.write", "admin")
		assert.ErrorIs(t, err, ErrMissingGroup)
		assert.False(t, errors.Is(err, ErrMissingScope))
	})
	t.Run("both missing", func(t *testing.T) {
		err := granted.RequireScopeAndGroup("app.read", "admin")
		assert.ErrorIs(t, err, ErrMissingScope)
		assert.ErrorIs(t, err, ErrMissingGroup)
	})
	t.Run("no groups at all", func(t *testing.T) {
		err := (&Identity{Scopes: []string{"app.write"}}).RequireScopeAndGroup("app.write", "operator")
		assert.ErrorIs(t, err, ErrMissingGroup)
		assert.False(t, errors.Is(err, ErrMissingScope))
	})
	t.Run("nil identity", func(t *testing.T) {
		var nilID *Identity
		err := nilID.RequireScopeAndGroup("app.write", "operator")
		assert.ErrorIs(t, err, ErrMissingScope)
		assert.ErrorIs(t, err, ErrMissingGroup)
	})
}
