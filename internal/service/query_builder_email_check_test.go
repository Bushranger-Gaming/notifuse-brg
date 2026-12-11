package service

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The result of the address check can be filtered on in a segment: "risky, not yet validated" is
// email_check_status equals risky and email_check_source equals import_rules.
func TestQueryBuilder_BuildSQL_EmailCheckFields(t *testing.T) {
	qb := NewQueryBuilder()
	leaf := func(filters ...*domain.DimensionFilter) *domain.TreeNode {
		return &domain.TreeNode{
			Kind: "leaf",
			Leaf: &domain.TreeNodeLeaf{Source: "contacts", Contact: &domain.ContactCondition{Filters: filters}},
		}
	}

	t.Run("risky and not yet validated", func(t *testing.T) {
		sql, args, err := qb.BuildSQL(leaf(
			&domain.DimensionFilter{FieldName: "email_check_status", FieldType: "string", Operator: "equals", StringValues: []string{"risky"}},
			&domain.DimensionFilter{FieldName: "email_check_source", FieldType: "string", Operator: "equals", StringValues: []string{"import_rules"}},
		))

		require.NoError(t, err)
		assert.Equal(t, "SELECT email FROM contacts WHERE (email_check_status = $1 AND email_check_source = $2)", sql)
		assert.Equal(t, []interface{}{"risky", "import_rules"}, args)
	})

	t.Run("by reason, and by whether it was ever checked", func(t *testing.T) {
		sql, _, err := qb.BuildSQL(leaf(
			&domain.DimensionFilter{FieldName: "email_check_reason", FieldType: "string", Operator: "equals", StringValues: []string{"role"}},
			&domain.DimensionFilter{FieldName: "email_check_at", FieldType: "time", Operator: "is_set"},
		))

		require.NoError(t, err)
		assert.Equal(t, "SELECT email FROM contacts WHERE (email_check_reason = $1 AND email_check_at IS NOT NULL)", sql)
	})
}
