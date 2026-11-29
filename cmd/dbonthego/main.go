// Command dbonthego is an interactive SQL shell over a database file.
// Besides SQL statements it accepts ".compact" to compact the log.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"dbonthego"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: dbonthego <file.db>")
		os.Exit(1)
	}
	db, err := dbonthego.Open(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer db.Close()

	sc := bufio.NewScanner(os.Stdin)
	for fmt.Print("> "); sc.Scan(); fmt.Print("> ") {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line == ".compact" {
			if err := db.KV.Compact(); err != nil {
				fmt.Println("error:", err)
			} else {
				fmt.Println("ok")
			}
			continue
		}
		r, err := db.Exec(line)
		if err != nil {
			fmt.Println("error:", err)
			continue
		}
		if len(r.Header) == 0 {
			fmt.Printf("%d row(s) affected\n", r.Updated)
			continue
		}
		fmt.Println(strings.Join(r.Header, "\t"))
		for _, row := range r.Values {
			cells := make([]string, len(row))
			for i, c := range row {
				if c.Type == dbonthego.TypeI64 {
					cells[i] = fmt.Sprint(c.I64)
				} else {
					cells[i] = string(c.Str)
				}
			}
			fmt.Println(strings.Join(cells, "\t"))
		}
	}
	fmt.Println()
}
