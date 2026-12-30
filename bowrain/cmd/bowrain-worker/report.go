package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/neokapi/neokapi/bowrain/cmd/internal/boot"
	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/blobcfg"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/bowrain/storage/fileuse"
	bloblocal "github.com/neokapi/neokapi/bowrain/storage/localblob"
)

// reportCommand counts the files that no row of the database uses, and changes nothing.
const reportCommand = "report-unused-files"

// reportAge is the age from which the report counts a file. The row for a new file can be
// written later than the file.
const reportAge = 7 * 24 * time.Hour

func reportUnusedFiles(args []string, out io.Writer) (err error) {
	flags := flag.NewFlagSet(reportCommand, flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), `Usage: bowrain-worker %s [--keys <file>]

Counts the files in the file storage that no row of the database uses, by kind and
month. It changes nothing. Files from the last 7 days are left out.

`, reportCommand)
		flags.PrintDefaults()
	}
	keysPath := flags.String("keys", "", "Also write the names of the unused and the unknown files to this new `file`")
	switch err := flags.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return nil
	case err != nil:
		return err
	case flags.NArg() > 0:
		return fmt.Errorf("unknown argument %q", flags.Arg(0))
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	files, err := reportFiles(ctx)
	if err != nil {
		return err
	}
	dbURL := os.Getenv("BOWRAIN_DATABASE_URL")
	if dbURL == "" {
		return errors.New("BOWRAIN_DATABASE_URL is required")
	}
	if err := boot.ValidatePostgresURL("BOWRAIN_DATABASE_URL", dbURL); err != nil {
		return err
	}
	db, err := storage.OpenPostgres(dbURL)
	if err != nil {
		return fmt.Errorf("open PostgreSQL: %w", err)
	}
	defer db.Close()
	if err := migrations.RefuseNewer(ctx, db); err != nil {
		return err
	}

	keys := bufio.NewWriter(io.Discard)
	if *keysPath != "" {
		file, openErr := os.OpenFile(*keysPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if openErr != nil {
			return fmt.Errorf("create the file for the names: %w", openErr)
		}
		defer func() { err = errors.Join(err, file.Close()) }()
		keys.Reset(file)
	}
	report, err := fileuse.Count(ctx, db, files, time.Now().Add(-reportAge), func(f fileuse.Found) error {
		if f.State == fileuse.Used {
			return nil
		}
		_, err := fmt.Fprintf(keys, "%s\t%s\t%s\t%d\t%s\n",
			f.State, f.Kind, f.Stored.UTC().Format(time.RFC3339), f.Size, f.Name)
		return err
	})
	if err != nil {
		return err
	}
	if err := keys.Flush(); err != nil {
		return fmt.Errorf("write the names: %w", err)
	}
	return printReport(out, report)
}

// reportFiles is the file storage of the worker. The report stops when it can't have it,
// instead of a report about an empty folder.
func reportFiles(ctx context.Context) (blobverify.Lister, error) {
	if blobcfg.S3Configured() {
		return blobcfg.NewS3FromEnv(ctx)
	}
	dir := workerLocalBlobDir()
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("open the file storage: %w", err)
	}
	return bloblocal.New(dir)
}

func printReport(out io.Writer, report *fileuse.Report) error {
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "STATE\tKIND\tMONTH\tFILES\tSIZE")
	totals := map[fileuse.State]fileuse.Total{}
	for _, l := range report.Lines {
		fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\n", l.State, l.Kind, l.Month, l.Files, megabytes(l.Size))
		sum := totals[l.State]
		totals[l.State] = fileuse.Total{Files: sum.Files + l.Files, Size: sum.Size + l.Size}
	}
	for _, state := range []fileuse.State{fileuse.Used, fileuse.Unused, fileuse.Unknown} {
		fmt.Fprintf(table, "%s\t\tall\t%d\t%s\n", state, totals[state].Files, megabytes(totals[state].Size))
	}
	fmt.Fprintf(table, "left out\t\tlast 7 days\t%d\t%s\n", report.Recent.Files, megabytes(report.Recent.Size))
	return table.Flush()
}

func megabytes(size int64) string { return fmt.Sprintf("%.1f MB", float64(size)/1e6) }
