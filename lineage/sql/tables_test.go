package sql_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/marmotdata/plugin-sdk/lineage/sql"
)

// crowd gives n tables no statement of these tests names.
func crowd(database, schema string, n int) []sql.ExtractSource {
	sources := make([]sql.ExtractSource, n)
	for i := range sources {
		sources[i] = sql.ExtractSource{MRN: fmt.Sprintf("mrn://crowd_%d", i), Database: database, Schema: schema, Table: fmt.Sprintf("crowd_%d", i), Columns: map[string]string{"id": "integer", "note": "text"}}
	}
	return sources
}

func TestExtractFindsTheTablesAStatementMeans(t *testing.T) {
	table := func(mrn, database, schema, name string, columns map[string]string) sql.ExtractSource {
		return sql.ExtractSource{MRN: mrn, Database: database, Schema: schema, Table: name, Columns: columns}
	}
	id := map[string]string{"id": "integer"}
	reads := func(mrns ...string) map[string][]pluginsdk.ColumnEdge {
		want := map[string][]pluginsdk.ColumnEdge{}
		for _, mrn := range mrns {
			want[mrn] = []pluginsdk.ColumnEdge{{FromColumns: []string{"id"}, ToColumn: "id", Confidence: 1}}
		}
		return want
	}
	tests := []struct {
		name, dialect, sql, defaultSchema string
		sources                           []sql.ExtractSource
		want                              map[string][]pluginsdk.ColumnEdge
	}{
		{
			name: "of one schema when another has the name too", dialect: "postgres", sql: "SELECT id FROM sales.orders",
			sources: []sql.ExtractSource{table("mrn://public", "", "public", "orders", id), table("mrn://sales", "", "sales", "orders", id)}, want: reads("mrn://sales"),
		},
		{
			name: "in public when the default schema has none", dialect: "postgres", sql: "SELECT id FROM orders", defaultSchema: "sales",
			sources: []sql.ExtractSource{table("mrn://public", "", "public", "orders", id), table("mrn://hr", "", "hr", "orders", id)}, want: reads("mrn://public"),
		},
		{
			name: "with spaces, dots and dashes", dialect: "postgres", sql: `SELECT a.id FROM "Odd Schema"."order lines.2026-01" a`,
			sources: []sql.ExtractSource{table("mrn://odd", "", "Odd Schema", "order lines.2026-01", id)}, want: reads("mrn://odd"),
		},
		{
			name: "with a quote", dialect: "postgres", sql: `SELECT id FROM "or""ders"`,
			sources: []sql.ExtractSource{table("mrn://quote", "", "public", `or"ders`, id)}, want: reads("mrn://quote"),
		},
		{
			name: "with a bracket", dialect: "mssql", sql: `SELECT id FROM [or]]ders]`,
			sources: []sql.ExtractSource{table("mrn://bracket", "", "dbo", `or]ders`, id)}, want: reads("mrn://bracket"),
		},
		{
			name: "of signs alone", dialect: "mysql", sql: "SELECT id FROM `!!`",
			sources: []sql.ExtractSource{table("mrn://signs", "", "", "!!", id)}, want: reads("mrn://signs"),
		},
		{
			name: "behind the row type of a column", dialect: "postgres", sql: "SELECT id, lower((home).street) AS street FROM people",
			sources: []sql.ExtractSource{
				table("mrn://people", "", "public", "people", map[string]string{"id": "integer", "home": "address"}),
				table("mrn://address", "", "public", "address", map[string]string{"street": "text"}),
			},
			want: map[string][]pluginsdk.ColumnEdge{"mrn://people": {
				{FromColumns: []string{"id"}, ToColumn: "id", Confidence: 1},
				{FromColumns: []string{"home"}, ToColumn: "street", Transform: "expression", Confidence: 1},
			}},
		},
		{
			name: "of a database named with another case", dialect: "mysql", sql: "SELECT id FROM Shop.orders",
			sources: []sql.ExtractSource{table("mrn://shop", "Shop", "", "orders", id), table("mrn://hr", "hr", "", "orders", id)}, want: reads("mrn://shop"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var e sql.Extractor
			sources := append(crowd("", tt.sources[0].Schema, 50), tt.sources...)
			req := sql.ExtractRequest{SQL: tt.sql, Dialect: tt.dialect, DefaultSchema: tt.defaultSchema, Sources: sources}
			got, err := e.Extract(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)

			req.Sources, req.Tables = nil, sql.PrepareTables(sources)
			got, err = e.Extract(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got, "with prepared tables")
		})
	}
}

// The parser loads all it is given, so a statement must not pay for the tables it doesn't read.
func TestExtractDoesNotGrowWithTheDatabase(t *testing.T) {
	for _, dialectName := range []string{"postgres", "cockroachdb", "redshift", "mysql", "mariadb", "mssql", "oracle", "snowflake", "trino", "bigquery"} {
		t.Run(dialectName, func(t *testing.T) {
			allocations := func(tables int) float64 {
				sources := append(crowd("shop", "", tables), sql.ExtractSource{MRN: "mrn://orders", Database: "shop", Table: "orders", Columns: map[string]string{"id": "integer"}})
				req := sql.ExtractRequest{SQL: "SELECT id FROM orders", Dialect: dialectName, DefaultDatabase: "shop", Tables: sql.PrepareTables(sources)}
				return testing.AllocsPerRun(5, func() {
					var e sql.Extractor
					_, _ = e.Extract(t.Context(), req)
				})
			}
			few, many := allocations(10), allocations(3000)
			assert.Less(t, many, few*1.2, "10 tables take %.0f allocations and 3,000 take %.0f", few, many)
		})
	}
}
