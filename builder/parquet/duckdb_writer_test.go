package parquet

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConvertToParquetReadsOnlySourceFile(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	defer db.Close()

	root := t.TempDir()
	sourceDir := filepath.Join(root, "source split")
	require.NoError(t, os.MkdirAll(sourceDir, 0o750))
	sourceFile := filepath.Join(sourceDir, "a.csv")
	require.NoError(t, os.WriteFile(sourceFile, []byte("id,name\n1,a\n2,b\n"), 0o600))
	// A sibling file must not be included: DuckDB receives one literal file
	// name, not a directory pattern.
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "b.csv"), []byte("id,name\n3,c\n4,d\n"), 0o600))

	exportDir := filepath.Join(root, "export") + string(os.PathSeparator)
	require.NoError(t, os.MkdirAll(exportDir, 0o750))

	writer := &duckdbWriter{db: db}
	require.NoError(t, writer.ConvertToParquet(context.Background(), "read_csv_auto", []string{sourceFile}, 1, exportDir))

	rows, err := db.Query(fmt.Sprintf("SELECT id FROM read_parquet(%s) ORDER BY id",
		duckDBStringLiteral(exportDir+"*.parquet")))
	require.NoError(t, err)
	defer rows.Close()

	var ids []int
	for rows.Next() {
		var id int
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int{1, 2}, ids)
}

func TestConvertToParquetReadsJSONSource(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	defer db.Close()
	if _, err := db.Exec("LOAD json"); err != nil {
		t.Skipf("duckdb json extension is not available: %v", err)
	}

	root := t.TempDir()
	sourceDir := filepath.Join(root, "source split")
	require.NoError(t, os.MkdirAll(sourceDir, 0o750))
	sourceFile := filepath.Join(sourceDir, "a.json")
	require.NoError(t, os.WriteFile(sourceFile, []byte("{\"id\":1}\n{\"id\":2}\n"), 0o600))
	// A sibling file must not be included: DuckDB receives one literal file
	// name, not a directory pattern.
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, "b.json"), []byte("{\"id\":3}\n"), 0o600))

	exportDir := filepath.Join(root, "export") + string(os.PathSeparator)
	require.NoError(t, os.MkdirAll(exportDir, 0o750))

	writer := &duckdbWriter{db: db}
	require.NoError(t, writer.ConvertToParquet(context.Background(), "read_json_auto", []string{sourceFile}, 1, exportDir))

	rows, err := db.Query(fmt.Sprintf("SELECT id FROM read_parquet(%s) ORDER BY id",
		duckDBStringLiteral(exportDir+"*.parquet")))
	require.NoError(t, err)
	defer rows.Close()

	var ids []int
	for rows.Next() {
		var id int
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int{1, 2}, ids)
}
