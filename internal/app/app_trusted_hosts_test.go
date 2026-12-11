package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/config"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// CUSTOM_ENDPOINT_TRUSTED_HOSTS is read by config and enforced by the DNS verification service the
// workspace service holds. This is the wire between them: a list that never reaches that service
// would leave every test green and the operator's setting inert.
func TestAppWiresCustomEndpointTrustedHosts(t *testing.T) {
	t.Run("the listed hosts reach the DNS service the workspace service uses", func(t *testing.T) {
		app := initialisedApp(t, func(cfg *config.Config) {
			cfg.CustomEndpointTrustedHosts = []string{"go.kangapokies2.com"}
		})

		require.NotNil(t, app.dnsVerificationService)
		held := unexportedField(t, app.workspaceService, "dnsVerificationService")
		require.False(t, held.IsNil())
		assert.Same(t, app.dnsVerificationService, readInterface(held),
			"the workspace service must hold the app's own DNS service")

		host, trusted := app.dnsVerificationService.TrustedEndpointHost("https://go.kangapokies2.com")
		assert.True(t, trusted)
		assert.Equal(t, "go.kangapokies2.com", host)

		_, trusted = app.dnsVerificationService.TrustedEndpointHost("https://other.kangapokies2.com")
		assert.False(t, trusted, "only the listed host")
	})

	t.Run("no list trusts nothing", func(t *testing.T) {
		app := initialisedApp(t, nil)

		_, trusted := app.dnsVerificationService.TrustedEndpointHost("https://go.kangapokies2.com")
		assert.False(t, trusted)
	})

	t.Run("each refused entry is logged once by its position and never by its value", func(t *testing.T) {
		var warnings []string
		mockDB, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = mockDB.Close() })

		cfg := createTestConfig()
		cfg.CustomEndpointTrustedHosts, cfg.CustomEndpointTrustedHostsIgnored =
			config.ParseCustomEndpointTrustedHosts("go.kangapokies2.com,*.secret-wildcard.example,https://secret-url.example")

		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		mockLogger := pkgmocks.NewMockLogger(ctrl)
		mockLogger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().WithFields(gomock.Any()).Return(mockLogger).AnyTimes()
		mockLogger.EXPECT().Info(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Debug(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Error(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Fatal(gomock.Any()).AnyTimes()
		mockLogger.EXPECT().Warn(gomock.Any()).Do(func(msg string) { warnings = append(warnings, msg) }).AnyTimes()

		require.NoError(t, pkgDatabase.InitializeConnectionManager(cfg, mockDB))
		t.Cleanup(pkgDatabase.ResetConnectionManager)

		app, ok := NewApp(cfg, WithLogger(mockLogger), WithMockDB(mockDB)).(*App)
		require.True(t, ok)
		require.NoError(t, app.InitRepositories())
		require.NoError(t, app.InitServices())

		var mine []string
		for _, w := range warnings {
			if strings.Contains(w, "CUSTOM_ENDPOINT_TRUSTED_HOSTS") {
				mine = append(mine, w)
			}
		}
		require.Len(t, mine, 2, "one line for each refused entry")
		assert.Contains(t, mine[0], fmt.Sprintf("entry %d ignored", 2))
		assert.Contains(t, mine[1], fmt.Sprintf("entry %d ignored", 3))
		for _, line := range mine {
			assert.NotContains(t, line, "secret-wildcard")
			assert.NotContains(t, line, "secret-url")
		}

		_, trusted := app.dnsVerificationService.TrustedEndpointHost("https://go.kangapokies2.com")
		assert.True(t, trusted, "the valid entry still applies")
	})
}
