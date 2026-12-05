// archive-usage backfills the usage ledger from archive files already written:
// it reads only their native usage events and never prints a payload
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/tanguc/tosun-logbook/internal/record"
	"github.com/tanguc/tosun-logbook/internal/usage"
)

var usageMark = []byte(`"event_type":"usage"`)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "backfill" {
		fmt.Fprintln(os.Stderr, "usage: archive-usage backfill --out DIR ARCHIVE_FILE_OR_DIR...")
		os.Exit(2)
	}
	flags := flag.NewFlagSet("archive-usage backfill", flag.ExitOnError)
	out := flags.String("out", "", "usage ledger directory")
	_ = flags.Parse(os.Args[2:])
	if *out == "" || flags.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: archive-usage backfill --out DIR ARCHIVE_FILE_OR_DIR...")
		os.Exit(2)
	}
	files, err := archiveFiles(flags.Args())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// its own file prefix: the live writer may append to today's usage file meanwhile
	ledger, err := usage.Open(*out, "backfill")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer ledger.Close()
	total := 0
	for _, name := range files {
		lines, err := readFile(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "skipped %s: %v\n", filepath.Base(name), err)
			continue
		}
		if err := ledger.Append(lines); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		total += len(lines)
	}
	fmt.Printf("%d usage lines from %d archive files\n", total, len(files))
}

// archive files in path order: a directory contributes its *.archive files
func archiveFiles(args []string) ([]string, error) {
	var files []string
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, arg)
			continue
		}
		matches, err := filepath.Glob(filepath.Join(arg, "*.archive"))
		if err != nil {
			return nil, err
		}
		files = append(files, matches...)
	}
	if len(files) == 0 {
		return nil, errors.New("no archive files")
	}
	sort.Strings(files)
	return files, nil
}

func readFile(name string) ([]usage.Line, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var lines []usage.Line
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 && bytes.Contains(raw, usageMark) {
			if line, ok := parse(raw); ok {
				lines = append(lines, line)
			}
		}
		if err == io.EOF {
			return lines, nil
		}
		if err != nil {
			return lines, err
		}
	}
}

func parse(raw []byte) (usage.Line, bool) {
	var e record.Event
	if json.Unmarshal(raw, &e) != nil || e.Type != "usage" {
		return usage.Line{}, false
	}
	return usage.FromUsage(e.ProducerID, e.NativeRequestID, e.Model, e.ObservedAt, e.Metadata)
}
