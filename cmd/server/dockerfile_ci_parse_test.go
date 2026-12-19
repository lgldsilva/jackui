package main

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Track only provable mappings from the checkout to the final workspace.
// Other instructions (e.g. RUN) are not interpreted as filesystem changes.
func parseCICopies(root, raw string) []string {
	var sources []string
	var cwd string
	continued := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") && strings.Contains(strings.ToLower(line), "escape=") || strings.Contains(line, "<<") {
			return nil
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		skip := continued
		continued = strings.HasSuffix(line, "\\")
		if skip {
			continue
		}
		fields := strings.Fields(line)
		args := fields[1:]
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			cwd, sources = "", nil
		case "WORKDIR":
			cwd = resolveWorkdir(cwd, args)
		case "ADD":
			sources = nil
		case "COPY":
			sources = applyCICopy(root, cwd, args, sources)
		}
	}
	return sources
}

func ambiguousPath(s string) bool {
	return strings.ContainsAny(s, "$\\\"'`<>")
}

func resolveWorkdir(cwd string, args []string) string {
	if len(args) != 1 || ambiguousPath(args[0]) {
		return ""
	}
	if path.IsAbs(args[0]) {
		return path.Clean(args[0])
	}
	if cwd == "" {
		return ""
	}
	return path.Join(cwd, args[0])
}

func applyCICopy(root, cwd string, args, previous []string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		if !strings.HasPrefix(args[0], "--chown=") && !strings.HasPrefix(args[0], "--chmod=") {
			return nil
		}
		args = args[1:]
	}
	if len(args) < 2 || slices.ContainsFunc(args, ambiguousPath) {
		return nil
	}
	dest := args[len(args)-1]
	target := resolveWorkdir(cwd, []string{dest})
	if target == "" || (len(args) > 2 && !strings.HasSuffix(dest, "/")) {
		return nil
	}
	if strings.HasSuffix(dest, "/") && target != "/" {
		target += "/"
	}
	for _, src := range args[:len(args)-1] {
		previous = recordCISource(root, src, target, previous)
	}
	return previous
}

func localCISource(root, src string) (os.FileInfo, bool) {
	if !filepath.IsLocal(src) || strings.ContainsAny(src, "*?[") {
		return nil, false
	}
	var info os.FileInfo
	var err error
	for _, part := range strings.Split(path.Clean(src), "/") {
		root = filepath.Join(root, part)
		info, err = os.Lstat(root)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
	}
	return info, info.IsDir() || info.Mode().IsRegular()
}

func overlapsCIPath(a, b string) bool {
	return a == "/" || b == "/" || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// A directory contributes its contents. Unknown sources may replace any
// earlier input under their destination, including a parent directory proof.
func recordCISource(root, src, dest string, sources []string) []string {
	info, known := localCISource(root, src)
	target := path.Clean(dest)
	if known && !info.IsDir() && strings.HasSuffix(dest, "/") {
		target = path.Join(dest, path.Base(src))
	}
	sources = slices.DeleteFunc(sources, func(prev string) bool {
		return overlapsCIPath(path.Join("/workspace", prev), target)
	})
	if known && target == path.Join("/workspace", src) {
		return append(sources, path.Clean(src))
	}
	return sources
}
