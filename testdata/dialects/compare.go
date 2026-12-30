// Command compare measures syntax agreement with recorded native decisions.
// Run it from this directory. The go tool ignores testdata in normal builds.
package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strings"

	db "github.com/bytebase/omni/databricks/parser"
	flink "github.com/bytebase/omni/flink/parser"
	hive "github.com/bytebase/omni/hive/parser"
	spark "github.com/bytebase/omni/spark/parser"
)

type counts struct{ accepted, rejected, missed, extra, unknown int }

func (c *counts) add(want string, ok bool) {
	switch want {
	case "accept":
		c.accepted++
		if !ok {
			c.missed++
		}
	case "reject":
		c.rejected++
		if ok {
			c.extra++
		}
	case "unknown":
		c.unknown++
	default:
		log.Fatalf("unexpected verdict %q", want)
	}
}

func compare(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var totals [2][3]counts
	differences := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.SplitN(line, "\t", 3)
		if len(cols) != 3 {
			return fmt.Errorf("invalid row %q", line)
		}
		sql := cols[2]
		result, err := db.Parse(sql)
		d := err == nil && len(result.Statements) == 1
		_, err = hive.Parse(sql)
		h := err == nil
		sr, se := spark.Parse(sql)
		fr, fe := flink.Parse(sql)
		so := se == nil && len(sr.Statements) == 1
		fo := fe == nil && len(fr.Statements) == 1
		totals[0][2].add(cols[0], so)
		totals[1][2].add(cols[1], fo)
		for i := range totals {
			totals[i][0].add(cols[i], d)
			totals[i][1].add(cols[i], h)
		}
		if (cols[0] != "unknown" && (cols[0] == "accept") != so) || (cols[1] != "unknown" && (cols[1] == "accept") != fo) {
			differences++
			if differences <= 20 {
				fmt.Printf("Mismatch %q Spark want %s got %t (%v), Flink want %s got %t (%v)\n", sql, cols[0], so, se, cols[1], fo, fe)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for i, engine := range []string{"Spark", "Flink"} {
		for j, parser := range []string{"Databricks", "Hive", engine + " Go"} {
			c := totals[i][j]
			fmt.Printf("%s %s vs %s: missed %d/%d accepted, extra %d/%d rejected, unknown %d\n", path, engine, parser, c.missed, c.accepted, c.extra, c.rejected, c.unknown)
		}
	}
	if differences > 0 {
		return fmt.Errorf("%d dialect differences", differences)
	}
	return nil
}

func main() {
	for _, path := range os.Args[1:] {
		if err := compare(path); err != nil {
			log.Fatal(err)
		}
	}
}
