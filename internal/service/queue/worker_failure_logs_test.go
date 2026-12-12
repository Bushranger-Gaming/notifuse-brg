package queue

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The logs of a failed send name the row and its message, never the person: the log
// is read where the address has no use, and the queue row keeps it for those who
// need it. The SMTP client already words its timeout errors with a stage and no
// address, so nothing the failure path writes may add one — a recipient field of
// its own making, or a server reply the classified error quotes verbatim.

// logLines renders the captured records, message and fields, as the lines they are
// logged as.
func logLines(records []logRecord) []string {
	var lines []string
	for _, record := range records {
		line := record.message
		for k, v := range record.fields {
			line += " " + k + "=" + fmt.Sprint(v)
		}
		lines = append(lines, line)
	}
	return lines
}

// TestEmailQueueWorker_FailureLogsOnATimeoutCarryNoAddress runs a send that timed
// out waiting for the relay and pins that no line the failure path logs carries an
// address: not the settlement's warning, not the classification's debug line.
func TestEmailQueueWorker_FailureLogsOnATimeoutCarryNoAddress(t *testing.T) {
	records := &logRecords{}
	rows := queuedRows("ses-1", 1)
	lt := newLaneTestWithLogger(t, DefaultWorkerConfig(), &capturingLogger{records: records}, rows...)

	// The SMTP client's own wording for a timed-out exchange: the stage and the
	// bound, no address.
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		Return(errors.New("failed to send email: RCPT TO timed out after 30s"))

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	require.NotEmpty(t, records.matching("Failed to send email"), "the failure was settled and logged")
	require.NotEmpty(t, records.matching("Classified send error"), "the classification was logged")
	records.assertNoAddress(t, rows[0].ContactEmail)
}

// TestEmailQueueWorker_ClassifiedErrorLogRedactsTheAddressTheServerErrorCarried
// covers the reply the server itself may name an address in: a rejection the SMTP
// client reports with the recipient in it. The classified error's debug line keeps
// the diagnosis without the address.
func TestEmailQueueWorker_ClassifiedErrorLogRedactsTheAddressTheServerErrorCarried(t *testing.T) {
	records := &logRecords{}
	rows := queuedRows("ses-1", 1)
	lt := newLaneTestWithLogger(t, DefaultWorkerConfig(), &capturingLogger{records: records}, rows...)

	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).
		Return(errors.New("failed to send email: RCPT TO rejected for " + rows[0].ContactEmail + " with code 550: mailbox unavailable"))

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	classified := records.matching("Classified send error")
	require.NotEmpty(t, classified, "the classification was logged")
	for _, line := range logLines(classified) {
		assert.NotContains(t, line, "@", "the classified error's debug line carries no address: %q", line)
	}

	// The settlement's warning quotes the same refusal, and keeps its code.
	settled := records.matching("Failed to send email")
	require.NotEmpty(t, settled, "the failure was settled and logged")
	for _, line := range logLines(settled) {
		assert.NotContains(t, line, "@", "the settlement's warning carries no address: %q", line)
		assert.Contains(t, line, "code 550", "the refusal itself is still said: %q", line)
	}
}

// An email the server took in full and never confirmed is said and counted, because its retry can
// arrive twice; any other failure is not.
func TestEmailQueueWorker_CountsTheEmailsTheServerNeverConfirmed(t *testing.T) {
	records := &logRecords{}
	rows := queuedRows("ses-1", 3)
	lt := newLaneTestWithLogger(t, DefaultWorkerConfig(), &capturingLogger{records: records}, rows...)
	unconfirmed := fmt.Errorf("failed to send email: the message reply timed out after 2m0s: %w", emailerror.ErrUnconfirmed)
	gomock.InOrder(
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(unconfirmed),
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(errors.New("failed to send email: RCPT timed out after 30s")),
		lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(unconfirmed),
	)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(nil))
	})

	said := records.matching("never confirmed")
	require.Len(t, said, 2)
	totals := []interface{}{said[0].fields["unconfirmed_total"], said[1].fields["unconfirmed_total"]}
	assert.ElementsMatch(t, []interface{}{int64(1), int64(2)}, totals)
	for _, line := range logLines(said) {
		assert.NotContains(t, line, "@")
	}
}
