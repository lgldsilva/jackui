package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCICopyPreservesTestReadPath(t *testing.T) {
	const file = "docker-compose.yml"
	const workflow = ".github/workflows"
	for _, tc := range []struct {
		name, instruction, path string
		want                    bool
	}{
		{"same file", "COPY docker-compose.yml ./docker-compose.yml", file, true},
		{"lowercase", "copy docker-compose.yml ./", file, true},
		{"continued", "COPY docker-compose.yml \\\n ./", file, false},
		{"absolute", "COPY docker-compose.yml /workspace/docker-compose.yml", file, true},
		{"files", "COPY --chown=1000:1000 --chmod=0644 Dockerfile.ci docker-compose.yml ./", file, true},
		{"directory", "COPY .github/workflows ./.github/workflows/", workflow, true},
		{"other name", "COPY docker-compose.yml ./wrong.yml", file, false},
		{"other directory", "COPY docker-compose.yml ./subdir/", file, false},
		{"other stage", "COPY --from=node docker-compose.yml ./docker-compose.yml", file, false},
		{"partial glob", "COPY .github/workflows/*.yaml ./.github/workflows/", workflow, false},
		{"flatten directory", "COPY .github/workflows ./.github/", workflow, false},
		{"wrong workdir", "WORKDIR /other\nCOPY docker-compose.yml ./", file, false},
		{"overwritten", "COPY docker-compose.yml ./\nCOPY Dockerfile.ci ./docker-compose.yml", file, false},
		{"overwritten from stage", "COPY docker-compose.yml ./\nCOPY --from=node /x /workspace/docker-compose.yml", file, false},
		{"discarded stage", "COPY docker-compose.yml ./\nFROM other\nWORKDIR /workspace", file, false},
		{"excluded", "COPY --exclude=*.yml .github/workflows ./.github/workflows", workflow, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := ciCopyFixture(t, tc.instruction)
			if got := copyCovered(dockerfileCISources(t, path), tc.path); got != tc.want {
				t.Errorf("%s covers %s = %t, want %t", tc.instruction, tc.path, got, tc.want)
			}
		})
	}
}

func ciCopyFixture(t *testing.T, instruction string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".github/workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docker-compose.yml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Dockerfile.ci")
	src := "FROM base\nWORKDIR /workspace\n" + instruction + "\nWORKDIR /workspace\nCOPY Dockerfile.ci ./Dockerfile.ci\n"
	if err := os.WriteFile(path, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
