package extractor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/google/uuid"

	"webircchat/internal/fsutil"
)

type Options struct {
	// StagingDir holds unfinished output. Empty means the download directory.
	StagingDir   string
	Passwords    []string
	DeleteSource bool
	Progress     func(message string)
}

type Result struct {
	Path          string
	SourceDeleted bool
	UsedPassword  bool
}

type job struct {
	Options
	ctx          context.Context
	work         string
	usedPassword bool
}

// Extract unpacks an archive and publishes the result in downloadDir: the entry
// itself if the archive holds a single file or folder, or else a folder named
// after the archive. Nothing appears in downloadDir until extraction succeeds.
// Cancelling ctx stops the running tool and removes unfinished output.
func Extract(ctx context.Context, archive, downloadDir string, o Options) (r Result, err error) {
	name := filepath.Base(archive)
	if !Supported(archive) {
		return r, fmt.Errorf("Unsupported archive: %s", name)
	}
	if o.StagingDir == "" {
		o.StagingDir = downloadDir
	}
	if o.Progress == nil {
		o.Progress = func(string) {}
	}
	for _, dir := range []string{o.StagingDir, downloadDir} {
		if err = os.MkdirAll(dir, 0777); err != nil {
			return r, err
		}
	}
	j := &job{Options: o, ctx: ctx, work: filepath.Join(o.StagingDir, ".extract-"+uuid.NewString())}
	if err = os.Mkdir(j.work, 0777); err != nil {
		return r, err
	}
	defer fsutil.RemoveAll(j.work)

	out := filepath.Join(j.work, "out")
	if err = os.Mkdir(out, 0777); err != nil {
		return r, err
	}
	j.Progress("Extracting " + name + "…")
	if err = j.unpack(archive, out); err != nil {
		return r, err
	}
	// Releases often wrap a multi-part RAR in a tar or zip.
	if set, _ := RarSet(name); set == "" {
		if err = j.nested(out, 0); err != nil {
			return r, err
		}
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		return r, err
	}
	if len(entries) > 0 {
		j.Progress("Moving to downloads…")
	}
	switch len(entries) {
	case 0:
		return r, errors.New("Archive contained no files")
	case 1:
		r.Path, err = fsutil.PublishMerge(ctx, filepath.Join(out, entries[0].Name()), downloadDir, entries[0].Name())
	default:
		r.Path, err = fsutil.PublishMerge(ctx, out, downloadDir, stem(name))
	}
	if err != nil {
		return r, err
	}
	r.UsedPassword = j.usedPassword
	if o.DeleteSource {
		// The files are already in place, so a leftover archive is not a failure.
		r.SourceDeleted = deleteArchive(archive) == nil
	}
	return r, nil
}

// nested extracts RAR archives found up to two folders deep, next to their
// volumes.
func (j *job) nested(dir string, depth int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case e.IsDir() && depth < 2:
			err = j.nested(path, depth+1)
		case e.Type().IsRegular() && primaryRar(e.Name()):
			j.Progress("Extracting nested " + e.Name() + "…")
			if err = j.unpack(path, dir); err == nil && j.DeleteSource {
				err = deleteArchive(path)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// unpack tries no password and then each saved one. Every attempt gets an empty
// directory, so that a wrong password leaves nothing behind.
func (j *job) unpack(archive, dest string) error {
	err := j.attempt(archive, dest, "")
	if !errors.Is(err, errPassword) {
		return err
	}
	count := fmt.Sprintf("%d saved password", len(j.Passwords))
	if len(j.Passwords) != 1 {
		count += "s"
	}
	if len(j.Passwords) == 0 {
		return errors.New("Archive is password-protected (add passwords to /config/extract-passwords.txt)")
	}
	j.Progress("Trying " + count + "…")
	for _, password := range j.Passwords {
		if err = j.attempt(archive, dest, password); !errors.Is(err, errPassword) {
			j.usedPassword = j.usedPassword || err == nil
			return err
		}
	}
	return fmt.Errorf("Archive is password-protected (tried %s)", count)
}

func (j *job) attempt(archive, dest, password string) error {
	try := filepath.Join(j.work, "try")
	if err := os.Mkdir(try, 0777); err != nil {
		return err
	}
	defer fsutil.RemoveAll(try)
	if err := unpack(j.ctx, archive, try, password); err != nil {
		return err
	}
	if err := sanitize(try); err != nil {
		return err
	}
	return merge(j.ctx, try, dest)
}

// merge moves the contents of source into dest. Existing files are replaced and
// existing folders are merged.
func merge(ctx context.Context, source, dest string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(source, e.Name()), filepath.Join(dest, e.Name())
		info, err := os.Lstat(to)
		if err == nil && info.IsDir() && e.IsDir() {
			err = merge(ctx, from, to)
		} else if err == nil || errors.Is(err, fs.ErrNotExist) {
			err = fsutil.Move(ctx, from, to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// deleteArchive removes the archive and the other volumes of its RAR set.
func deleteArchive(archive string) error {
	files := []string{archive}
	if set, _ := RarSet(archive); set != "" {
		_, volumes, err := Volumes(filepath.Dir(archive), set)
		if err != nil {
			return err
		}
		files = append(files, volumes...)
	}
	var failures []error
	for _, path := range files {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

var leftover = regexp.MustCompile(`^\.extract-[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$`)

// Leftovers finds staging directories of extractions that a crash interrupted.
func Leftovers(stagingDir string) []string {
	entries, _ := os.ReadDir(stagingDir)
	var found []string
	for _, e := range entries {
		if e.IsDir() && leftover.MatchString(e.Name()) {
			found = append(found, filepath.Join(stagingDir, e.Name()))
		}
	}
	return found
}
