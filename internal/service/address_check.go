package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// addressCheckBatchSize bounds the addresses of one database lookup.
const addressCheckBatchSize = 1000

// AddressChecker is what the contact and list services ask to check addresses. The one
// implementation is AddressCheckService; services hold the interface so a test can stand in.
type AddressChecker interface {
	// CheckEmails checks the addresses and returns one result per input, in order.
	CheckEmails(ctx context.Context, workspaceID string, emails []string) ([]addresscheck.Result, error)
}

// addressCheckingChecker is the part of addresscheck.Checker the service uses, so the DNS side
// can be swapped for a fake without a resolver.
type addressCheckingChecker interface {
	CheckBatch(ctx context.Context, emails []string, known addresscheck.Known) []addresscheck.Result
}

// AddressCheckService checks addresses against the rules of pkg/addresscheck and what the
// workspace already knows: its suppressions (a hard bounce or a complaint, kept after the
// contact is deleted) and which addresses already received a delivered message.
type AddressCheckService struct {
	checker      addressCheckingChecker
	suppressions domain.EmailSuppressionRepository
	contacts     domain.ContactRepository
	logger       logger.Logger
}

// NewAddressCheckService builds the shared checker of the contact and list services.
func NewAddressCheckService(checker addressCheckingChecker, suppressions domain.EmailSuppressionRepository, contacts domain.ContactRepository, log logger.Logger) *AddressCheckService {
	return &AddressCheckService{checker: checker, suppressions: suppressions, contacts: contacts, logger: log}
}

// optionedChecker is a checker that also takes the rule options (addresscheck.Checker does).
type optionedChecker interface {
	CheckBatchWith(ctx context.Context, emails []string, known addresscheck.Known, opts addresscheck.Options) []addresscheck.Result
}

// CheckEmails reads the workspace's facts about the addresses in batches, then runs the rules.
// A failure to read them is an error, not a pass: an address whose suppression could not be
// looked up must not be waved through as if it had none.
func (s *AddressCheckService) CheckEmails(ctx context.Context, workspaceID string, emails []string) ([]addresscheck.Result, error) {
	return s.CheckEmailsWith(ctx, workspaceID, emails, addresscheck.Options{})
}

// CheckEmailsWith is CheckEmails with rules switched off for a caller whose workspace chose so
// (the email validation integration's typo and disposable options).
func (s *AddressCheckService) CheckEmailsWith(ctx context.Context, workspaceID string, emails []string, opts addresscheck.Options) ([]addresscheck.Result, error) {
	known := addresscheck.Known{
		Suppressed: map[string]string{},
		Delivered:  map[string]bool{},
	}

	// Only the addresses with something to look up: the empty and duplicate ones cost nothing.
	lookup := make([]string, 0, len(emails))
	seen := make(map[string]struct{}, len(emails))
	for _, email := range emails {
		email = domain.NormalizeEmail(email)
		if email == "" {
			continue
		}
		if _, dup := seen[email]; dup {
			continue
		}
		seen[email] = struct{}{}
		lookup = append(lookup, email)
	}

	for start := 0; start < len(lookup); start += addressCheckBatchSize {
		end := start + addressCheckBatchSize
		if end > len(lookup) {
			end = len(lookup)
		}
		chunk := lookup[start:end]

		suppressed, err := s.suppressions.GetMany(ctx, workspaceID, chunk)
		if err != nil {
			return nil, fmt.Errorf("failed to read email suppressions: %w", err)
		}
		for email, cause := range suppressed {
			known.Suppressed[email] = cause
		}

		delivered, err := s.contacts.DeliveredEmails(ctx, workspaceID, chunk)
		if err != nil {
			return nil, fmt.Errorf("failed to read delivery history: %w", err)
		}
		for email := range delivered {
			known.Delivered[email] = true
		}
	}

	if with, ok := s.checker.(optionedChecker); ok {
		return with.CheckBatchWith(ctx, emails, known, opts), nil
	}
	return s.checker.CheckBatch(ctx, emails, known), nil
}

// emailCheckWrite is a check result as the repository stores it on the contact, stamped now.
func emailCheckWrite(result addresscheck.Result, at time.Time) domain.EmailCheckWrite {
	return domain.EmailCheckWrite{
		Email:  result.Email,
		Status: string(result.Status),
		Reason: result.ReasonCode,
		Source: result.Source,
		At:     at.UTC(),
	}
}
