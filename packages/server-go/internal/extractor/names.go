// Package extractor unpacks downloaded archives with the tools in the Docker
// image: tar, unzip, 7z and unrar.
package extractor

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	tarName    = regexp.MustCompile(`(?i)\.(?:tar(?:\.(?:gz|bz2|xz|zst))?|tgz|tbz2|txz|tzst)$`)
	zipName    = regexp.MustCompile(`(?i)\.zip$`)
	sevenName  = regexp.MustCompile(`(?i)\.7z$`)
	rarName    = regexp.MustCompile(`(?i)\.rar$`)
	partName   = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.rar$`)
	oldVolume  = regexp.MustCompile(`(?i)^(.*)\.[rs]\d{2,}$`)
	unsafePath = regexp.MustCompile(`^[/\\]|^[A-Za-z]:|(?:^|[/\\])\.\.(?:[/\\]|$)`)
)

// Supported reports whether Extract can open the file. Only the first volume of
// a RAR set qualifies.
func Supported(path string) bool {
	name := filepath.Base(path)
	return tarName.MatchString(name) || zipName.MatchString(name) || sevenName.MatchString(name) || primaryRar(name)
}

func primaryRar(name string) bool {
	_, first := RarSet(name)
	return first
}

// RarSet returns an ID shared by all volumes of a RAR archive, or "" for other
// files. "x.part1.rar" and "x.rar" are the first volumes of "x.part2.rar" and
// "x.r00".
func RarSet(name string) (set string, first bool) {
	name = filepath.Base(name)
	if m := partName.FindStringSubmatch(name); m != nil {
		n, err := strconv.Atoi(m[2])
		return strings.ToLower(m[1]) + ".part", err == nil && n <= 1
	}
	if m := oldVolume.FindStringSubmatch(name); m != nil {
		return strings.ToLower(m[1]) + ".", false
	}
	if rarName.MatchString(name) {
		return strings.ToLower(name[:len(name)-len("rar")]), true
	}
	return "", false
}

// Volumes lists the files of a RAR set in dir. first is empty if the first
// volume is missing.
func Volumes(dir, set string) (first string, all []string, err error) {
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		if s, primary := RarSet(e.Name()); e.Type().IsRegular() && s == set && set != "" {
			path := filepath.Join(dir, e.Name())
			all = append(all, path)
			if primary {
				first = path
			}
		}
	}
	return first, all, err
}

var suffixes = regexp.MustCompile(`(?i)(?:\.tar\.(?:gz|bz2|xz|zst)|\.part\d+\.rar|\.(?:tar|tgz|tbz2|txz|tzst|zip|7z|rar))$`)

func stem(name string) string {
	if s := suffixes.ReplaceAllString(name, ""); s != "" {
		return s
	}
	return "extracted"
}

// validate rejects an archive if any entry could be written outside of the
// target directory.
func validate(entries []string) error {
	for _, raw := range entries {
		if entry := strings.TrimSpace(raw); unsafePath.MatchString(entry) {
			return fmt.Errorf("Unsafe archive path rejected: %s", entry)
		}
	}
	return nil
}

// sanitize removes links that lead out of root, and devices and pipes. It also
// makes every directory accessible, so that the result can be moved or deleted.
func sanitize(root string) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				return err
			}
			// WalkDir calls this before it reads the directory.
			if mode := info.Mode().Perm(); mode&0700 != 0700 {
				return os.Chmod(path, mode|0700)
			}
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			// Resolve the link on disk. Its text alone can look harmless when it
			// passes through another link. Absolute links break after the move.
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			target, err := filepath.EvalSymlinks(path)
			if err == nil && !filepath.IsAbs(link) && (target == root || strings.HasPrefix(target, root+"/")) {
				return nil
			}
			return os.Remove(path)
		case !d.Type().IsRegular():
			return os.Remove(path)
		}
		return nil
	})
}
