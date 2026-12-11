package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/meaningforge/metis/app/tooling/compatibility"
)

func modelCompatibility(args []string) int {
	fs := flag.NewFlagSet("metis model compatibility", flag.ContinueOnError)
	model := fs.String("model", "", "standalone Ossie model")
	receipt := fs.String("dbt-receipt", "", "dbt acceptance capture JSON")
	name := fs.String("dbt-case", "", "case in the dbt capture")
	dialect := fs.String("dialect", "", "limit query compilation to one built-in dialect")
	request := fs.String("request-json", "", "compile this query for each built-in dialect")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	targets := []string{"DORIS", "CLICKHOUSE", "DUCKDB"}
	if *dialect != "" {
		d := strings.ToUpper(*dialect)
		if *request == "" || (d != "DORIS" && d != "CLICKHOUSE" && d != "DUCKDB") {
			fs.Usage()
			return 2
		}
		targets = []string{d}
	}
	if *model == "" || (*receipt == "") != (*name == "") || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	raw, err := os.ReadFile(*model)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	report, doc, err := compatibility.Inspect(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *receipt != "" {
		evidence, err := os.ReadFile(*receipt)
		if err == nil {
			err = report.ApplyDBTReceipt(evidence, *name)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	report.CheckMigration(raw)
	ok := report.Schema == "passed" && report.Load == "passed" && report.ConversionLoss != "reported"
	if *request != "" {
		req, err := LoadRequestFile(*request)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		for _, dialect := range targets {
			c := compatibility.QueryCheck{Dialect: dialect, Status: "not_run"}
			if doc != nil && report.Schema == "passed" && report.ConversionLoss != "reported" {
				_, err := Compile(context.Background(), doc, dialect, req, false)
				if err != nil {
					c.Status = "failed"
					c.Detail = err.Error()
					ok = false
				} else {
					c.Status = "passed"
				}
			}
			report.Queries = append(report.Queries, c)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !ok {
		return 1
	}
	return 0
}

func migrateModel(args []string) int {
	fs := flag.NewFlagSet("metis model migrate", flag.ContinueOnError)
	model := fs.String("model", "", "standalone Ossie model")
	receipt := fs.String("dbt-receipt", "", "dbt acceptance capture JSON")
	name := fs.String("dbt-case", "", "case in dbt capture")
	review := fs.String("dbt-review", "", "digest-bound reviewed physical column and metric types")
	to := fs.String("to", "", "target Ossie version")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *model == "" || fs.NArg() != 0 || (*to != "0.2.0.dev0" && *to != "0.3.0.dev0") {
		fs.Usage()
		return 2
	}
	raw, err := os.ReadFile(*model)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var out []byte
	if *review != "" || *receipt != "" || *name != "" {
		if *to != "0.2.0.dev0" || *review == "" || *receipt == "" || *name == "" {
			fs.Usage()
			return 2
		}
		evidence, e := os.ReadFile(*receipt)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 1
		}
		fixes, e := os.ReadFile(*review)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 1
		}
		out, err = compatibility.MigrateDBT(raw, evidence, fixes, *name)
	} else {
		out, err = compatibility.MigrateSimple(raw)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var header struct{ Version string }
	if err := json.Unmarshal(out, &header); err != nil || header.Version != *to {
		fmt.Fprintln(os.Stderr, "source and target versions must differ")
		return 1
	}
	if _, err := os.Stdout.Write(out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func exportDuckDBModel(args []string) int {
	fs := flag.NewFlagSet("metis model export-duckdb", flag.ContinueOnError)
	model := fs.String("model", "", "standalone 0.3 Ossie model")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *model == "" || fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	raw, err := os.ReadFile(*model)
	if err == nil {
		var ddl string
		ddl, err = compatibility.DuckDBRelations(raw)
		if err == nil {
			_, err = fmt.Fprint(os.Stdout, ddl)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
