package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The night pause is asked in exactly the places the decision names: the queue worker (the
// fetch and the last moment before the hand-over) and the answers that read it back (the
// night pause API, the flows', the broadcasts' and the sender domains'). Transactional mail,
// the SMTP bridge, system mail and the console's test sends call EmailService.SendEmail
// directly and never pass through the worker, so nothing of them is paused — which this
// pins by naming every file of the service layer that may so much as mention the pause's
// question: a new one that does is either a read-back that belongs on this list or a leak.
func TestTheNightPauseIsAskedOnlyByTheWorkerAndTheAnswers(t *testing.T) {
	// The question, as the functions that answer it are called.
	asked := []string{"NightPauseInForce(", "NightPauseWindowHolds(", "NightPauseRowPaused("}
	// The readers: the worker (in internal/service/queue, checked for below), and the
	// read-back answers of this package.
	readers := map[string]bool{
		"night_pause_service.go":     true,
		"automation_service.go":      true,
		"broadcast_service.go":       true,
		"sender_domain_service.go":   true,
		"sender_warmup_engine.go":    true, // the reset-moment pass, not the pause itself; listed so a rename is seen
		"night_pause_scope_test.go":  true,
		"night_pause_service_test.go": true,
	}

	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		// Only this package's own files: the worker lives in the queue subpackage and is
		// checked below, and the broadcast subpackage has its own files.
		if filepath.Dir(path) != "." || !strings.HasSuffix(path, ".go") {
			return nil
		}
		if !readers[info.Name()] {
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			for _, ask := range asked {
				assert.NotContains(t, string(content), ask,
					"%s asks the night pause: a read-back answer belongs on the list, anything else is a leak", path)
			}
		}
		return nil
	})
	require.NoError(t, err)

	// And the worker, where the whole question lives.
	worker, err := os.ReadFile(filepath.Join("queue", "worker.go"))
	require.NoError(t, err)
	assert.Contains(t, string(worker), "checkNightPause", "the worker asks the pause at the last moment")
}
