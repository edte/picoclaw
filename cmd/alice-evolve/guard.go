package main

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

var (
	picoclawForbiddenExact = map[string]bool{
		"pkg/tools/fs/filesystem.go":   true,
		"pkg/tools/shell.go":           true,
		"pkg/tools/self_evolve.go":     true,
		"web/backend/api/mijia_proxy.go": true,
		"web/backend/api/gateway.go":   true,
		"web/backend/main.go":          true,
		"go.mod":                       true,
		"go.sum":                       true,
	}

	picoclawForbiddenPrefixes = []string{
		"cmd/alice-evolve/",
		"web/frontend/",
		".git/",
	}

	oxbridgeForbiddenExact = map[string]bool{
		"config.py":                    true,
		"core/utils/config.py":         true,
		"core/utils/config_loader.py":  true,
	}

	secretLinePatterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-[A-Za-z0-9]{15,}`),
		regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._-]{20,}`),
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)(api_key|access_key|app_secret|client_secret|password)\s*[:=]\s*["'][A-Za-z0-9._-]{12,}["']`),
	}
)

func normalizeRelPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, `"`)
	p = strings.ReplaceAll(p, `\`, `/`)
	p = strings.TrimPrefix(p, "./")
	return path.Clean(p)
}

func isSensitiveFilename(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	if strings.HasPrefix(base, ".security") || base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	if base == "auth.json" || base == "secrets.key" || base == "id_ed25519" || base == "id_rsa" {
		return true
	}
	if strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".enc") {
		return true
	}
	return false
}

// CheckChangedFiles enforces immutable security boundaries before building or deploying.
func CheckChangedFiles(target string, rawFiles []string) error {
	if len(rawFiles) == 0 {
		return fmt.Errorf("no modified files detected in /opt/src/%s", target)
	}

	var violations []string
	for _, raw := range rawFiles {
		rel := normalizeRelPath(raw)
		if rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
			violations = append(violations, fmt.Sprintf("%s (invalid path)", raw))
			continue
		}
		if isSensitiveFilename(rel) {
			violations = append(violations, fmt.Sprintf("%s (sensitive file)", rel))
			continue
		}

		switch target {
		case "picoclaw":
			if picoclawForbiddenExact[rel] {
				violations = append(violations, fmt.Sprintf("%s (protected security/core file)", rel))
				continue
			}
			for _, pfx := range picoclawForbiddenPrefixes {
				if strings.HasPrefix(rel, pfx) {
					violations = append(violations, fmt.Sprintf("%s (protected directory %s)", rel, pfx))
					break
				}
			}
		case "oxbridge":
			if oxbridgeForbiddenExact[rel] {
				violations = append(violations, fmt.Sprintf("%s (protected config/security file)", rel))
				continue
			}
			if !strings.HasPrefix(rel, "core/") && !strings.HasPrefix(rel, "tests/") {
				violations = append(violations, fmt.Sprintf("%s (only core/ and tests/ are allowed for oxbridge self-evolution)", rel))
			}
		default:
			return fmt.Errorf("unsupported target %q (want picoclaw or oxbridge)", target)
		}
	}

	if len(violations) > 0 {
		return fmt.Errorf("blocked by self-evolution security gate: %s", strings.Join(violations, "; "))
	}
	return nil
}

// ScanDiffForSecrets checks added lines (or raw file contents) for accidental secret leaks.
func ScanDiffForSecrets(text string) error {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "-") {
			continue
		}
		for _, re := range secretLinePatterns {
			if re.MatchString(line) {
				return fmt.Errorf("potential secret/credential detected in diff matching %q", re.String())
			}
		}
	}
	return nil
}

// ChangedGoPackages maps changed .go files to deduplicated relative Go package paths (e.g. ./pkg/tools).
func ChangedGoPackages(rawFiles []string) []string {
	seen := make(map[string]struct{})
	for _, raw := range rawFiles {
		rel := normalizeRelPath(raw)
		if !strings.HasSuffix(rel, ".go") {
			continue
		}
		dir := path.Dir(rel)
		pkg := "."
		if dir != "." && dir != "" {
			pkg = "./" + dir
		}
		seen[pkg] = struct{}{}
	}
	pkgs := make([]string, 0, len(seen))
	for pkg := range seen {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	return pkgs
}
