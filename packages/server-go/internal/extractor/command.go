package extractor

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

var (
	errPassword = errors.New("Archive is password-protected")
	// ErrMissingVolume means that other parts of a RAR set are not there yet.
	ErrMissingVolume = errors.New("RAR volume is missing")

	passwordText = regexp.MustCompile(`(?i)password|encrypted`)
	volumeText   = regexp.MustCompile(`(?i)cannot find volume|missing volume`)
)

// capped keeps a hostile archive's listing from filling memory.
type capped struct {
	bytes.Buffer
	full bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.Len()+len(p) > 32<<20 {
		c.full = true
		return 0, errors.New("output too long")
	}
	return c.Buffer.Write(p)
}

type exitError struct {
	cmd, detail string
	code        int
}

func (e *exitError) Error() string { return fmt.Sprintf("%s failed: %s", e.cmd, e.detail) }

// run executes one tool. archive is removed from its messages before they are
// searched, because a filename can contain "password".
func run(ctx context.Context, archive, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// The tools decode passwords and filenames by locale.
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	// tar starts a decompressor, so stop the whole group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr capped
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, exec.ErrNotFound):
		return "", fmt.Errorf("%s is not installed: %w", name, exec.ErrNotFound)
	case stdout.full || stderr.full:
		return "", fmt.Errorf("%s failed: too much output", name)
	case err == nil:
		return stdout.String(), nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return "", err
	}
	detail := strings.TrimSpace(stderr.String())
	if detail == "" {
		detail = strings.TrimSpace(stdout.String())
	}
	if detail = strings.ReplaceAll(detail, archive, filepath.Base(archive)); detail == "" {
		detail = err.Error()
	}
	search := strings.ReplaceAll(detail, filepath.Base(archive), "")
	switch code := exit.ExitCode(); {
	case volumeText.MatchString(search):
		return "", ErrMissingVolume
	case name == "unzip" && code == 82, name == "unrar" && code == 11, passwordText.MatchString(search):
		return "", errPassword
	default:
		line, _, _ := strings.Cut(detail, "\n")
		if r := []rune(line); len(r) > 200 {
			line = string(r[:200])
		}
		return "", &exitError{name, strings.TrimSpace(line), code}
	}
}

func lines(s string) []string { return strings.Split(s, "\n") }

// unpack lists the archive, checks its paths and then extracts it to dest.
func unpack(ctx context.Context, archive, dest, password string) error {
	name := filepath.Base(archive)
	switch {
	case tarName.MatchString(name):
		// --force-local stops tar from reading "host:file" in the path.
		list, err := run(ctx, archive, "tar", "--force-local", "-tf", archive)
		if err == nil {
			err = validate(lines(list))
		}
		if err == nil {
			_, err = run(ctx, archive, "tar", "--force-local", "-xf", archive, "--no-same-owner", "-C", dest)
		}
		return err
	case zipName.MatchString(name):
		return orSevenZip(ctx, archive, dest, password, unzip)
	case sevenName.MatchString(name):
		return sevenZip(ctx, archive, dest, password)
	case primaryRar(name):
		return orSevenZip(ctx, archive, dest, password, unrar)
	}
	return fmt.Errorf("Unsupported archive format: %s", name)
}

type tool func(ctx context.Context, archive, dest, password string) error

func orSevenZip(ctx context.Context, archive, dest, password string, fn tool) error {
	err := fn(ctx, archive, dest, password)
	if errors.Is(err, exec.ErrNotFound) {
		return sevenZip(ctx, archive, dest, password)
	}
	return err
}

func unzip(ctx context.Context, archive, dest, password string) error {
	list, err := run(ctx, archive, "unzip", "-Z1", archive)
	if err == nil {
		err = validate(lines(list))
	}
	if err != nil {
		return err
	}
	_, err = run(ctx, archive, "unzip", "-o", "-q", "-P", password, archive, "-d", dest)
	var exit *exitError
	if errors.As(err, &exit) {
		switch exit.code {
		case 1:
			// A warning, but also the only sign that encrypted entries were
			// skipped if the archive has plain ones too.
			if zipEncrypted(archive) {
				return errPassword
			}
			return nil
		case 81: // AES encryption, or a compression method unzip does not have.
			return sevenZip(ctx, archive, dest, password)
		}
	}
	return err
}

func zipEncrypted(archive string) bool {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return false
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Flags&1 != 0 {
			return true
		}
	}
	return false
}

func sevenZip(ctx context.Context, archive, dest, password string) error {
	list, err := run(ctx, archive, "7z", "l", "-slt", "-p"+password, archive)
	if err != nil {
		return err
	}
	// Paths before the separator describe the archive itself.
	_, list, _ = strings.Cut(list, "\n----------\n")
	var entries []string
	for _, line := range lines(list) {
		if path, ok := strings.CutPrefix(line, "Path = "); ok {
			entries = append(entries, path)
		}
	}
	if err = validate(entries); err != nil {
		return err
	}
	_, err = run(ctx, archive, "7z", "x", "-y", "-bd", "-p"+password, "-o"+dest, archive)
	return err
}

func unrar(ctx context.Context, archive, dest, password string) error {
	flag := "-p" + password
	if password == "" {
		flag = "-p-" // Do not ask.
	}
	// -v also lists files that start in later volumes.
	list, err := run(ctx, archive, "unrar", "lb", "-v", flag, archive)
	if err == nil {
		err = validate(lines(list))
	}
	if err == nil {
		// -idq keeps error messages, which name a missing volume.
		_, err = run(ctx, archive, "unrar", "x", "-idq", "-y", "-o+", flag, archive, dest+"/")
	}
	return err
}
