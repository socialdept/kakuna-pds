package main

// kakuna's commands in Cocoon's database needs tests: what each asks for before it opens the database, and the one that
// never opens it.
func init() {
	noDatabase = append(noDatabase, "frontend")
	commandArgs["move-database"] = []string{"--to-db-type", "sqlite", "--to-db-name", "moved.db"}
	commandArgs["export"] = []string{"--out", "exported"}
	commandArgs["import"] = []string{"--from", "missing.zip"}
	commandArgs["backup"] = []string{"--out", "backup.zip"}
}
