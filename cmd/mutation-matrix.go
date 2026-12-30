//go:build ignore

// Split the nightly mutation scope by production lines, largest package first.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The previous --exclude-files patterns matched module-relative paths.
var excluded = regexp.MustCompile(`(ui|web|electron|cmd|internal/(db|dbtest|dbutil|streamer|nodedownloads|nodelease|` +
	`publicationdrive|publicationintent|publicationrequest|publicationseed|publicationstream|publicationworker|` +
	`localstream|audiometa|transcode|handlers|middleware|jackett|tmdb|imagesearch|lyrics|subtitles|musictrending|` +
	`watchlist|transmissionrpc|downloader|downloads|mailer|push|gluetun|preview|transfer|library|playlists|history|stats|auth|ai))/`)

// gremlins v0.6.0 emits no JSON when there are no mutation sites. Identify
// those packages before the run so a missing report always means failure.
func mutable(path string, src []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	if err != nil {
		log.Fatal(err)
	}
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.IncDecStmt:
			return true
		case *ast.UnaryExpr:
			if n.Op == token.SUB || n.Op == token.ADD {
				return true
			}
		case *ast.BinaryExpr:
			switch n.Op {
			case token.ADD, token.SUB, token.MUL, token.QUO, token.REM,
				token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
				return true
			}
		}
	}
	return false
}

func main() {
	lines, sites := map[string]int{}, map[string]bool{}
	files := bufio.NewScanner(os.Stdin)
	for files.Scan() {
		path := files.Text()
		if strings.HasSuffix(path, "_test.go") || excluded.MatchString(path) {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			log.Fatal(err)
		}
		dir := filepath.Dir(path)
		lines[dir] += bytes.Count(src, []byte("\n"))
		sites[dir] = sites[dir] || mutable(path, src)
	}
	if err := files.Err(); err != nil {
		log.Fatal(err)
	}
	dirs := slices.Sorted(maps.Keys(lines))
	slices.SortStableFunc(dirs, func(a, b string) int { return cmp.Compare(lines[b], lines[a]) })
	var load [8]int
	var shards [len(load)][]string
	var empty []string
	for _, dir := range dirs {
		if !sites[dir] {
			empty = append(empty, dir)
			continue
		}
		i := slices.Index(load[:], slices.Min(load[:]))
		shards[i] = append(shards[i], dir)
		load[i] += lines[dir]
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"shards": shards, "empty": empty}); err != nil {
		log.Fatal(err)
	}
}
