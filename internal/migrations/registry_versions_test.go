package migrations

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// declaredMigrationVersions reads the migration source files (vN.go, not their tests) and returns, for
// each, the version its GetMajorVersion method returns. It reads the source rather than the
// registry on purpose: the registry is a map, so two files claiming one version leave a single entry
// and the other is invisible there.
func declaredMigrationVersions(t *testing.T) map[string]float64 {
	t.Helper()
	files, err := filepath.Glob("v[0-9]*.go")
	require.NoError(t, err)
	versions := map[string]float64{}
	fset := token.NewFileSet()
	for _, file := range files {
		if filepath.Ext(file) != ".go" || regexp.MustCompile(`_test\.go$`).MatchString(file) {
			continue
		}
		src, err := os.ReadFile(file)
		require.NoError(t, err)
		parsed, err := parser.ParseFile(fset, file, src, 0)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "GetMajorVersion" || fn.Body == nil {
				continue
			}
			for _, stmt := range fn.Body.List {
				ret, ok := stmt.(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					continue
				}
				lit, ok := ret.Results[0].(*ast.BasicLit)
				require.True(t, ok, "%s: GetMajorVersion must return a literal so the version can be read from the source", file)
				value, err := strconv.ParseFloat(lit.Value, 64)
				require.NoError(t, err, file)
				versions[file] = value
			}
		}
	}
	return versions
}

// Two migration files claiming one version: whichever registers last wins and the other never
// runs on any database. The next version number is always the next free one; this is what makes a
// collision between two branches a failing test instead of a silent loss.
func TestMigrationFiles_NoVersionIsClaimedTwice(t *testing.T) {
	byVersion := map[float64][]string{}
	for file, version := range declaredMigrationVersions(t) {
		byVersion[version] = append(byVersion[version], file)
	}
	for version, files := range byVersion {
		sort.Strings(files)
		assert.Len(t, files, 1, "version %v is claimed by %v", version, files)
	}
}

// vN.go holds version N, every file registers, and nothing registers without a file: the three
// ways a number and a file drift apart.
func TestMigrationFiles_MatchTheRegistry(t *testing.T) {
	declared := declaredMigrationVersions(t)
	require.NotEmpty(t, declared)

	nameVersion := regexp.MustCompile(`^v([0-9]+)\.go$`)
	fromFiles := map[float64]bool{}
	for file, version := range declared {
		match := nameVersion.FindStringSubmatch(file)
		require.NotNil(t, match, "%s declares a migration but is not named vN.go", file)
		number, _ := strconv.ParseFloat(match[1], 64)
		assert.Equal(t, number, version, "%s declares version %v", file, version)
		fromFiles[version] = true
	}

	for _, migration := range GetRegisteredMigrations() {
		assert.True(t, fromFiles[migration.GetMajorVersion()], "version %v is registered but no vN.go declares it", migration.GetMajorVersion())
	}
	assert.Len(t, GetRegisteredMigrations(), len(fromFiles), "every migration file registers itself")
}

// A gap in the numbers is a migration someone meant to ship and did not, or a number skipped to
// avoid a collision instead of taking the next free one.
func TestMigrationFiles_VersionsAreContiguous(t *testing.T) {
	registered := GetRegisteredMigrations()
	require.NotEmpty(t, registered)
	first := registered[0].GetMajorVersion()
	for i, migration := range registered {
		assert.Equal(t, first+float64(i), migration.GetMajorVersion(), fmt.Sprintf("the migration after %v", first+float64(i)-1))
	}
}

// The newest migration is at or below the code version: above it, the dispatcher never selects it.
func TestMigrationFiles_NewestIsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	registered := GetRegisteredMigrations()
	newest := registered[len(registered)-1].GetMajorVersion()
	assert.LessOrEqual(t, newest, codeVersion, "migration %v is above the code version and never runs", newest)
	assert.Equal(t, newest, codeVersion, "the code version is the newest migration: a schema change bumps the major")
}
