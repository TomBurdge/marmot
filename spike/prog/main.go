// Throwaway spike: does a duckdb-go binary with ducklake compiled in work?
//
//	spike create <dir>   builds a small DuckLake catalog in <dir>
//	spike <catalog>      attaches it read-only and reads it back
//
// Extension auto-install and auto-load are off, so it only passes when
// ducklake is statically linked.
package main

import (
	"database/sql"
	"fmt"
	"os"

	_ "github.com/duckdb/duckdb-go/v2"
)

func main() {
	db, err := sql.Open("duckdb", "")
	must(err, "open")
	defer db.Close()
	db.SetMaxOpenConns(1)

	var platform, version string
	var mode sql.NullString
	must(db.QueryRow("SELECT platform FROM pragma_platform()").Scan(&platform), "platform")
	must(db.QueryRow("SELECT version()").Scan(&version), "version")
	_ = db.QueryRow("SELECT install_mode FROM duckdb_extensions() WHERE extension_name = 'ducklake'").Scan(&mode)
	fmt.Println("duckdb", version, "platform", platform, "ducklake install_mode:", mode.String)

	run(db, "SET autoinstall_known_extensions = false", "SET autoload_known_extensions = false", "LOAD ducklake")

	if len(os.Args) == 3 && os.Args[1] == "create" {
		dir := os.Args[2]
		run(db,
			"ATTACH 'ducklake:"+dir+"/meta.ducklake' AS lk (DATA_PATH '"+dir+"/data/')",
			"CREATE SCHEMA lk.sales",
			"CREATE TABLE lk.sales.orders (id INT NOT NULL, tags VARCHAR[], addr STRUCT(city VARCHAR, zip INT))",
			"INSERT INTO lk.sales.orders SELECT range, ['a'], {'city': 'x', 'zip': 1} FROM range(10000)",
			"COMMENT ON TABLE lk.sales.orders IS 'order table'",
			"ALTER TABLE lk.sales.orders SET PARTITIONED BY (id)",
			"CREATE VIEW lk.sales.v AS SELECT id FROM lk.sales.orders",
			"DETACH lk",
		)
		fmt.Println("CREATED")
		return
	}

	run(db, "ATTACH 'ducklake:"+os.Args[1]+"' AS lk (READ_ONLY)")
	rows, err := db.Query("SELECT schema_name, table_name, comment FROM duckdb_tables() WHERE database_name = 'lk'")
	must(err, "list tables")
	for rows.Next() {
		var s, t string
		var c sql.NullString
		must(rows.Scan(&s, &t, &c), "scan")
		fmt.Printf("table: %s.%s comment=%q\n", s, t, c.String)
	}
	for _, q := range []string{
		"SELECT count(*) FROM duckdb_columns() WHERE database_name = 'lk'",
		"SELECT count(*) FROM ducklake_table_info('lk')",
		"SELECT count(*) FROM ducklake_snapshots('lk')",
		"SELECT count(*) FROM __ducklake_metadata_lk.ducklake_partition_column",
		"SELECT value FROM __ducklake_metadata_lk.ducklake_metadata WHERE key = 'version'",
	} {
		var v string
		must(db.QueryRow(q).Scan(&v), q)
		fmt.Printf("%s -> %s\n", q, v)
	}
	fmt.Println("SUCCESS")
}

func run(db *sql.DB, stmts ...string) {
	for _, s := range stmts {
		_, err := db.Exec(s)
		must(err, s)
		fmt.Println("ok:", s)
	}
}

func must(err error, what string) {
	if err != nil {
		fmt.Printf("FAIL at %s: %v\n", what, err)
		os.Exit(1)
	}
}
