package migrations

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockMigration is a mock implementation of MajorMigrationInterface for testing
type mockMigration struct {
	version            float64
	hasSystemUpdate    bool
	hasWorkspaceUpdate bool
}

func (m *mockMigration) GetMajorVersion() float64 {
	return m.version
}

func (m *mockMigration) HasSystemUpdate() bool {
	return m.hasSystemUpdate
}

func (m *mockMigration) HasWorkspaceUpdate() bool {
	return m.hasWorkspaceUpdate
}

func (m *mockMigration) ShouldRestartServer() bool {
	return false
}

func (m *mockMigration) UpdateSystem(ctx context.Context, config *config.Config, db DBExecutor) error {
	return nil
}

func (m *mockMigration) UpdateWorkspace(ctx context.Context, config *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	return nil
}

func TestMigrationRegistryImpl_Register(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	migration := &mockMigration{version: 3.0}

	registry.Register(migration)

	assert.Len(t, registry.migrations, 1)
	assert.Equal(t, migration, registry.migrations[3.0])
}

func TestMigrationRegistryImpl_GetMigrations(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	// Add migrations in random order
	migration1 := &mockMigration{version: 3.0}
	migration2 := &mockMigration{version: 1.0}
	migration3 := &mockMigration{version: 2.0}

	registry.Register(migration1)
	registry.Register(migration2)
	registry.Register(migration3)

	migrations := registry.GetMigrations()

	require.Len(t, migrations, 3)

	// Should be sorted by version
	assert.Equal(t, 1.0, migrations[0].GetMajorVersion())
	assert.Equal(t, 2.0, migrations[1].GetMajorVersion())
	assert.Equal(t, 3.0, migrations[2].GetMajorVersion())
}

func TestMigrationRegistryImpl_GetMigrations_Empty(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	migrations := registry.GetMigrations()

	assert.Len(t, migrations, 0)
}

func TestMigrationRegistryImpl_GetMigration(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	migration := &mockMigration{version: 3.0}
	registry.Register(migration)

	// Test existing migration
	result, exists := registry.GetMigration(3.0)
	assert.True(t, exists)
	assert.Equal(t, migration, result)

	// Test non-existing migration
	result, exists = registry.GetMigration(5.0)
	assert.False(t, exists)
	assert.Nil(t, result)
}

// A version registered twice is refused: the registry is a map, so accepting it would keep only
// the last migration to register and the first would silently never run.
func TestMigrationRegistryImpl_RegisterRefusesADuplicateVersion(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	migration1 := &mockMigration{version: 3.0, hasSystemUpdate: true}
	migration2 := &mockMigration{version: 3.0, hasSystemUpdate: false}

	registry.Register(migration1)
	assert.PanicsWithValue(t,
		"migrations: version 3 is registered twice (*migrations.mockMigration and *migrations.mockMigration): take the next free version number",
		func() { registry.Register(migration2) })

	// The first registration is untouched.
	assert.Len(t, registry.migrations, 1)
	result, exists := registry.GetMigration(3.0)
	assert.True(t, exists)
	assert.Equal(t, migration1, result)
	assert.True(t, result.HasSystemUpdate())
}

func TestDefaultRegistry_Register(t *testing.T) {
	// Save original state
	originalMigrations := make(map[float64]MajorMigrationInterface)
	for k, v := range DefaultRegistry.migrations {
		originalMigrations[k] = v
	}

	// Clean up after test
	defer func() {
		DefaultRegistry.migrations = originalMigrations
	}()

	// Clear registry for test
	DefaultRegistry.migrations = make(map[float64]MajorMigrationInterface)

	migration := &mockMigration{version: 4.0}

	Register(migration)

	assert.Len(t, DefaultRegistry.migrations, 1)
	assert.Equal(t, migration, DefaultRegistry.migrations[4.0])
}

func TestGetRegisteredMigrations(t *testing.T) {
	// Save original state
	originalMigrations := make(map[float64]MajorMigrationInterface)
	for k, v := range DefaultRegistry.migrations {
		originalMigrations[k] = v
	}

	// Clean up after test
	defer func() {
		DefaultRegistry.migrations = originalMigrations
	}()

	// Clear registry for test
	DefaultRegistry.migrations = make(map[float64]MajorMigrationInterface)

	migration1 := &mockMigration{version: 2.0}
	migration2 := &mockMigration{version: 1.0}

	Register(migration1)
	Register(migration2)

	migrations := GetRegisteredMigrations()

	require.Len(t, migrations, 2)

	// Should be sorted by version
	assert.Equal(t, 1.0, migrations[0].GetMajorVersion())
	assert.Equal(t, 2.0, migrations[1].GetMajorVersion())
}

func TestGetRegisteredMigration(t *testing.T) {
	// Save original state
	originalMigrations := make(map[float64]MajorMigrationInterface)
	for k, v := range DefaultRegistry.migrations {
		originalMigrations[k] = v
	}

	// Clean up after test
	defer func() {
		DefaultRegistry.migrations = originalMigrations
	}()

	// Clear registry for test
	DefaultRegistry.migrations = make(map[float64]MajorMigrationInterface)

	migration := &mockMigration{version: 3.0}
	Register(migration)

	// Test existing migration
	result, exists := GetRegisteredMigration(3.0)
	assert.True(t, exists)
	assert.Equal(t, migration, result)

	// Test non-existing migration
	result, exists = GetRegisteredMigration(5.0)
	assert.False(t, exists)
	assert.Nil(t, result)
}

func TestMigrationRegistryImpl_ConcurrentAccess(t *testing.T) {
	registry := &MigrationRegistryImpl{
		migrations: make(map[float64]MajorMigrationInterface),
	}

	migration := &mockMigration{version: 1.0}
	registry.Register(migration)

	// Test concurrent reads don't panic
	done := make(chan bool, 2)

	go func() {
		for i := 0; i < 100; i++ {
			registry.GetMigrations()
			registry.GetMigration(1.0)
		}
		done <- true
	}()

	go func() {
		for i := 0; i < 100; i++ {
			registry.GetMigrations()
			registry.GetMigration(1.0)
		}
		done <- true
	}()

	// Wait for both goroutines to complete
	<-done
	<-done

	// Verify registry is still consistent
	migrations := registry.GetMigrations()
	assert.Len(t, migrations, 1)
	assert.Equal(t, 1.0, migrations[0].GetMajorVersion())
}

// The registry is a map keyed by version, so a second migration claiming a version already
// taken silently replaces the first: its schema change never runs and nothing fails. This reads the
// sources, where both claims are still visible: every migration file registers one VnMigration,
// the registered type of each version is named for that version, and the registry holds as many
// of them as the sources register.
func TestMigrationSources_NoTwoMigrationsClaimOneVersion(t *testing.T) {
	files, err := filepath.Glob("v*.go")
	require.NoError(t, err)

	registerCall := regexp.MustCompile(`Register\(&(V\d+Migration)\{\}\)`)
	registered := map[string]string{} // type name -> file
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, match := range registerCall.FindAllStringSubmatch(string(source), -1) {
			if other, dup := registered[match[1]]; dup {
				t.Errorf("%s is registered by both %s and %s", match[1], other, file)
			}
			registered[match[1]] = file
		}
	}
	require.NotEmpty(t, registered, "the sources register migrations")

	named := regexp.MustCompile(`^V(\d+)Migration$`)
	inRegistry := 0
	for _, migration := range GetRegisteredMigrations() {
		name := reflect.TypeOf(migration).Elem().Name()
		match := named.FindStringSubmatch(name)
		if match == nil {
			continue // a test double
		}
		inRegistry++
		assert.Equal(t, match[1], strconv.Itoa(int(migration.GetMajorVersion())),
			"%s answers for the version its name says: two types claiming one version replace each other in the registry", name)
	}
	assert.Equal(t, len(registered), inRegistry,
		"every migration the sources register is in the registry: a version claimed twice leaves one out")
}
