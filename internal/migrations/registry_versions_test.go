package migrations

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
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

// reservedByAnotherBranch are the versions a branch that is not merged here yet will take: this branch skips them on purpose (it has to take the next
// free one above, or the two would collide when merged). Empty them as the branches land: a number listed here that a file claims is refused.
var reservedByAnotherBranch = map[float64]bool{63: true}

// A gap in the numbers is a migration someone meant to ship and did not, or a number skipped to
// avoid a collision instead of taking the next free one. The one gap that is allowed is a version another branch has reserved.
func TestMigrationFiles_VersionsAreContiguous(t *testing.T) {
	registered := GetRegisteredMigrations()
	require.NotEmpty(t, registered)
	expected := registered[0].GetMajorVersion()
	for _, migration := range registered {
		for reservedByAnotherBranch[expected] {
			expected++
		}
		assert.Equal(t, expected, migration.GetMajorVersion(), fmt.Sprintf("the migration after %v", expected-1))
		assert.False(t, reservedByAnotherBranch[migration.GetMajorVersion()], "version %v is reserved by another branch", migration.GetMajorVersion())
		expected = migration.GetMajorVersion() + 1
	}
}

// checkCodeVersionAgainstNewestMigration says whether a code version and the newest migration
// belong together. The MAJOR of the code version is the newest migration: a schema change bumps
// the major, and the minor moves for everything else, so a code-only release (51.1 with the newest
// migration 51) is valid. A newest migration above the code version never runs (the dispatcher
// selects only versions up to the code's), and a major with no migration behind it is a schema
// change that forgot its migration.
func checkCodeVersionAgainstNewestMigration(codeVersion, newestMigration float64) error {
	if newestMigration > codeVersion {
		return fmt.Errorf("migration %v is above the code version %v and never runs", newestMigration, codeVersion)
	}
	if math.Floor(codeVersion) != newestMigration {
		return fmt.Errorf("the code version %v has major %v, but the newest migration is %v: a schema change bumps the major, and takes a migration", codeVersion, math.Floor(codeVersion), newestMigration)
	}
	return nil
}

func TestCheckCodeVersionAgainstNewestMigration(t *testing.T) {
	for _, tc := range []struct {
		name            string
		code, migration float64
		wantErr         bool
	}{
		{"the release that shipped the migration", 51.0, 51, false},
		{"a code-only minor release after it", 51.1, 51, false},
		{"a later code-only minor release", 51.12, 51, false},
		{"the code is behind the newest migration", 50.9, 51, true},
		{"the code is a major behind", 50.0, 51, true},
		{"a major bumped with no migration behind it", 52.0, 51, true},
		{"a minor of a major with no migration behind it", 52.3, 51, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCodeVersionAgainstNewestMigration(tc.code, tc.migration)
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// The newest migration is the major of the code version: above it, the dispatcher never selects
// it; below it, a schema change has no migration. A code-only minor release (51.1) is fine.
func TestMigrationFiles_NewestIsReachableFromTheCodeVersion(t *testing.T) {
	codeVersion, err := GetCurrentCodeVersion()
	require.NoError(t, err)
	registered := GetRegisteredMigrations()
	newest := registered[len(registered)-1].GetMajorVersion()
	assert.NoError(t, checkCodeVersionAgainstNewestMigration(codeVersion, newest))
}
