package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Every foreign key has an index whose leading columns are the key's
// columns, so deleting a parent row (an account, a team, a custom role)
// never scans the whole referencing table under the deleting transaction's
// locks (migrations 000060 and 000061). A new foreign key without one fails
// here.
func TestIntegration_ForeignKeysAreIndexed(t *testing.T) {
	pool := testPool(t)
	// Tables that need no index, and why.
	exempt := map[string]string{
		"setup_state(completed_by)": "the table holds a single row",
	}
	rows, err := pool.Query(context.Background(), `
		SELECT c.conrelid::regclass::text || '(' ||
		       (SELECT string_agg(a.attname, ',' ORDER BY k.ord)
		          FROM unnest(c.conkey) WITH ORDINALITY k(n, ord)
		          JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.n) || ')'
		  FROM pg_constraint c
		 WHERE c.contype = 'f'
		   AND NOT EXISTS (
		       SELECT 1 FROM pg_index i
		        WHERE i.indrelid = c.conrelid
		          AND (i.indkey::int2[])[0:array_length(c.conkey, 1) - 1] @> c.conkey
		          AND (i.indkey::int2[])[0:array_length(c.conkey, 1) - 1] <@ c.conkey)
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, fk := range missing {
		if _, ok := exempt[fk]; !ok {
			t.Errorf("foreign key %s has no index leading with its columns", fk)
		}
	}
}
