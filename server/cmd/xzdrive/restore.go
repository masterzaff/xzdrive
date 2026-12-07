package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"xzdrive/internal/backup"
)

// restore puts a backup in place of the server's database and server
// secret. The server must be stopped.
func restore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	force := fs.Bool("force", false, "replace an existing database (it is kept aside as *.before-restore-<time>)")
	kitFile := fs.String("kit", "", "a recovery kit file to open the backup with, if the passphrase changed since it was made")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: xzdrive restore [-force] [-kit FILE] BACKUP\n\nStop the server first. Uses XZD_DATA_DIR and XZD_KEY_DIR like the server.")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return fmt.Errorf("name one backup file")
	}
	dataDir := env("XZD_DATA_DIR", "./data")
	o := backup.RestoreOptions{
		DataDir: dataDir,
		KeyDir:  env("XZD_KEY_DIR", filepath.Join(dataDir, "keys")),
		Force:   *force,
	}
	if *kitFile != "" {
		b, err := os.ReadFile(*kitFile)
		if err != nil {
			return err
		}
		o.Kit = strings.TrimSpace(string(b))
	}
	fmt.Fprintln(os.Stderr, "Make sure the xzdrive server is stopped.")
	pass, err := readPassphrase()
	if err != nil {
		return err
	}
	o.Passphrase = pass
	m, err := backup.Restore(context.Background(), fs.Arg(0), o)
	clear(pass)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Restored the backup from %s (xzdrive %s) into %s.\n", m.CreatedAt.Local().Format("2 Jan 2006 15:04"), m.AppVersion, dataDir)
	fmt.Fprintln(os.Stderr, "Start the server and unlock encryption with the passphrase. Search rebuilds by itself; turn auto-unlock on again if you used it.")
	return nil
}

// readPassphrase asks on the terminal without echo, or reads one line from
// standard input when it isn't a terminal.
func readPassphrase() ([]byte, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Encryption passphrase: ")
		p, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return p, err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return nil, fmt.Errorf("reading the passphrase: %w", err)
	}
	return []byte(strings.TrimRight(line, "\r\n")), nil
}
