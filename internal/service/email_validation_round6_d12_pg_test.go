package service_test

// D12: the report's file name does not double the .csv of the file the job was named after.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationD12_TheReportsFileNameDropsTheJobNamesOwnCsv(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("cold-batch-7.csv", "safe1@example.test", "invalid1@example.test")
	b.run(20, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)

	var all, rejected strings.Builder
	name, err := b.svc.Report(b.ctx, evWS, res.JobID, &all)
	require.NoError(t, err)
	assert.Equal(t, "email-validation-cold-batch-7.csv", name)
	name, err = b.svc.ReportOnly(b.ctx, evWS, res.JobID, "rejected", &rejected)
	require.NoError(t, err)
	assert.Equal(t, "email-validation-cold-batch-7-rejected.csv", name)
}
