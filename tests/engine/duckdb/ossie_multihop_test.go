//go:build duckdb

package duckdb_test

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	native "github.com/duckdb/duckdb-go/v2"
	service "github.com/meaningforge/metis/app/service/semantic"
	"github.com/meaningforge/metis/query"
)

// Compare the two result bags on the same database, including NULLs and
// multiplicity. Read the reference SQL and data from the pinned upstream blobs.
func TestOssieMultihopReference(t *testing.T) {
	gitDir := os.Getenv("OSSIE_GIT_DIR")
	if gitDir == "" {
		t.Skip("set OSSIE_GIT_DIR to an Apache Ossie Git object database")
	}
	const ref = "9628b7203ea944134e6ae3b62dacecc60ed6bb42"
	readUpstream := func(t *testing.T, path string) string {
		t.Helper()
		b, err := exec.Command("git", "--git-dir", gitDir, "cat-file", "blob", ref+":compliance/query/"+path).Output()
		if err != nil {
			t.Fatalf("read pinned Ossie %s: %v", path, err)
		}
		return string(b)
	}
	path := filepath.Join(t.TempDir(), "upstream.duckdb")
	conn, err := native.NewConnector(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(conn)
	defer db.Close()
	if _, err := db.Exec(readUpstream(t, "scott/scott.sql")); err != nil {
		t.Fatal(err)
	}
	// B07 uses an explicit range join. Expose exactly those matching pairs as
	// an ordinary relation so Métis can follow declared equijoins to the grade.
	if _, err := db.Exec(`CREATE VIEW scott.emp_grade AS SELECT e.empno,s.grade FROM scott.emp e
		JOIN scott.salgrade s ON e.sal BETWEEN s.losal AND s.hisal`); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/scott_multihop.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rt := scopedRuntime(t, raw, path)
	for _, tc := range []struct {
		name, file string
		metrics    []query.MetricRef
		group      string
		filters    query.Predicate
		groups     int
	}{
		{"B7", "b07_three_way_join_fan_out.ost", []query.MetricRef{{Name: "employees"}, {Name: "salary"}, {Name: "departments"}}, "grade", nil, 5},
		// B08b starts at bonus. Only bonus recipients belong to its population.
		{"B8b", "b08_many_to_many_chasm_trap.ost", []query.MetricRef{{Name: "salary"}, {Name: "bonuses"}, {Name: "bonus_amount"}, {Name: "pets"}}, "ename", query.Predicate{query.Leaf("job", query.FilterIsNotNull, nil)}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := readUpstream(t, tc.file)
			_, section, ok := strings.Cut(script, "# "+tc.name+".")
			if !ok {
				t.Fatalf("missing upstream case %s", tc.name)
			}
			_, expansion, ok := strings.Cut(section, "> {_|\n")
			if !ok {
				t.Fatal("missing reference SQL")
			}
			reference, _, ok := strings.Cut(expansion, "\n|_} : string")
			if !ok {
				t.Fatal("unterminated reference SQL")
			}
			request := query.SemanticQuery{Project: "sales", Model: "scott_model", Metrics: tc.metrics, Dimensions: []query.DimensionRef{{Name: tc.group}}, Filters: tc.filters}
			result, err := rt.Compile.Compile(context.Background(), service.CompileRequest{Query: request, Dialect: "DUCKDB"})
			if err != nil {
				t.Fatal(err)
			}
			rendered := result.SqlRenderResult
			var params []any
			for _, p := range rendered.Parameters {
				params = append(params, p.Value)
			}
			comparison := "WITH actual AS (" + rendered.SQL + "), expected AS (" + reference + `) SELECT
			(SELECT count(*) FROM actual),
			(SELECT count(*) FROM (SELECT * FROM expected EXCEPT ALL SELECT * FROM actual)),
			(SELECT count(*) FROM (SELECT * FROM actual EXCEPT ALL SELECT * FROM expected))`
			var count, missing, extra int
			if err := db.QueryRow(comparison, params...).Scan(&count, &missing, &extra); err != nil {
				t.Fatal(err)
			}
			if count != tc.groups || missing != 0 || extra != 0 {
				t.Fatalf("groups=%d missing=%d extra=%d", count, missing, extra)
			}
		})
	}
}
