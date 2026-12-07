package controller

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

func repositoryMonitorEvidenceTailTestHead(lines int) string {
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, "--- PASS: TestStep%03d (0.00s)\n", i)
	}
	return b.String()
}

func repositoryMonitorEvidenceTailSpanCases() []repositoryMonitorEvidenceLeakCase {
	v := repositoryMonitorEvidenceLeakValue
	body := repositoryMonitorEvidenceTestPEMBody(12)
	begin, end := "-----"+"BEGIN RSA PRIVATE KEY-----", "-----"+"END RSA PRIVATE KEY-----"
	pemSecrets := make([]string, 0, len(body))
	for _, line := range body {
		pemSecrets = append(pemSecrets, line[:20])
	}
	plain := make([]string, 0, 12)
	for i := range 12 {
		plain = append(plain, fmt.Sprintf("key material line %02d)", i))
	}
	return append(repositoryMonitorEvidenceLeakCases(),
		repositoryMonitorEvidenceLeakCase{name: "pem block", input: "loading key)\n" + begin + "\n" + strings.Join(body, "\n") + "\n" + end + "\ndone)", secrets: pemSecrets},
		repositoryMonitorEvidenceLeakCase{name: "pem block without an end", input: "loading key)\n" + begin + "\n" + strings.Join(body, "\n"), secrets: pemSecrets},
		repositoryMonitorEvidenceLeakCase{name: "pem block with statement lines inside", input: "loading key)\n" + begin + "\n" + strings.Join(plain, "\n") + "\n" + end + "\ndone)", secrets: plain},
		repositoryMonitorEvidenceLeakCase{name: "pem block with statement lines and no end", input: "loading key)\n" + begin + "\n" + strings.Join(plain, "\n"), secrets: plain},
		repositoryMonitorEvidenceLeakCase{name: "yaml block scalar", input: "config:\n  password: |\n" + strings.Repeat("    violet meadow (copper kettle)\n", 12) + "    " + v + "\n  user: bot)", secrets: []string{v, "violet meadow"}},
		repositoryMonitorEvidenceLeakCase{name: "quoted value over many lines", input: "password: \"violet meadow\n" + strings.Repeat("  copper kettle amber forest)\n", 20) + "  " + v + "\"\ndone)", secrets: []string{v, "copper kettle"}},
		repositoryMonitorEvidenceLeakCase{name: "assignment across blank lines", input: "export API_TOKEN=\n\n\n\n" + v + "\ndone)", secrets: []string{v}},
		repositoryMonitorEvidenceLeakCase{name: "authorization header across lines", input: "Authorization:\n\n  Bearer\n  " + v + "\ndone)", secrets: []string{v}},
		repositoryMonitorEvidenceLeakCase{name: "token split over single-word lines", input: "+ echo gh" + "p_A1b2C3d4\\\nE5f6G7h8\\\nI9j0K1l2\\\nM3n4O5p6\\\nQ7r8S9t0)\ndone)", secrets: []string{"E5f6G7h8", "I9j0K1l2", "M3n4O5p6", "Q7r8S9t0"}},
	)
}

func TestRepositoryMonitorEvidenceTailWithholdsValuesSpanningTheCut(t *testing.T) {
	t.Parallel()
	head := repositoryMonitorEvidenceTailTestHead(24)
	for _, tc := range repositoryMonitorEvidenceTailSpanCases() {
		t.Run(tc.name, func(t *testing.T) {
			log := head + tc.input
			for window := 1; window <= len(tc.input)+2; window++ {
				lines, cut := repositoryMonitorEvidenceSanitizedTailLines(log, window)
				if !cut {
					t.Fatalf("window %d: a cut log was not marked truncated", window)
				}
				got := strings.Join(lines, "\n")
				for _, secret := range tc.secrets {
					if strings.Contains(got, secret) {
						t.Fatalf("window %d kept %q: %q", window, secret, got)
					}
				}
			}
		})
	}
}

func TestRepositoryMonitorEvidenceTailStartsAtASafeLine(t *testing.T) {
	t.Parallel()
	v := repositoryMonitorEvidenceLeakValue
	tail := repositoryMonitorEvidenceTailTestHead(8) + "--- FAIL: TestDeploy (0.01s)"
	for _, tc := range []struct {
		name, before, first string
		keepFirst           bool
	}{
		{name: "line before the cut ends a statement", before: "make: *** [test] Error 1)\n", first: "exit status 2", keepFirst: true},
		{name: "key ending the line before the cut", before: "API_TOKEN=\n", first: v},
		{name: "key many blank lines before the cut", before: "password:" + strings.Repeat("\n", 10), first: v},
		{name: "authorization header many blank lines before the cut", before: "Authorization:" + strings.Repeat("\n", 10), first: v},
		{name: "json header list opened before the cut", before: "  \"Authorization\": [\n", first: "    \"Bearer " + v + "\""},
		{name: "authorization scheme before the cut", before: "Authorization: Bearer\n", first: v},
		{name: "escaped continuation before the cut", before: "+ echo " + v[:8] + "\\\n", first: v[8:]},
		{name: "quoted value opened before the cut", before: "password: \"violet meadow\n", first: "copper kettle\")"},
		{name: "block scalar opened before the cut", before: "  client_secret: |\n", first: "    copper kettle)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := repositoryMonitorEvidenceTailTestHead(16) + tc.before + tc.first + "\n" + tail
			lines, cut := repositoryMonitorEvidenceSanitizedTailLines(log, len(tc.first)+1+len(tail))
			got := strings.Join(lines, "\n")
			if !cut || strings.Contains(got, tc.first) != tc.keepFirst || !strings.HasSuffix(got, "--- FAIL: TestDeploy (0.01s)") {
				t.Fatalf("tail = %q (cut %v), want %q kept = %v and the failing test kept", got, cut, tc.first, tc.keepFirst)
			}
		})
	}
	lines, cut := repositoryMonitorEvidenceSanitizedTailLines(strings.Repeat("x", 300)+"\n"+strings.Repeat("y", 300), 200)
	if !cut || len(lines) != 1 || lines[0] != repositoryMonitorEvidenceRedactedLine {
		t.Fatalf("tail without a complete line = %q (cut %v), want it withheld", lines, cut)
	}
	steps := strings.Repeat("ok  example.com/pkg/a 0.12s\n", 40) + "FAIL example.com/pkg/b 0.03s"
	for _, tc := range []struct {
		name, log string
		window    int
		want      string
	}{
		{name: "blank line after a closed statement", log: strings.Repeat("ok  example.com/pkg/a 0.12s\n", 10) + "done)\n\n" + steps, window: len(steps), want: steps},
		{name: "closed statement before the window", log: strings.Repeat("ok  example.com/pkg/a 0.12s\n", 10) + "##[endgroup]\n" + steps, window: len(steps) - 30, want: steps},
		{name: "no closed statement within twice the window", log: "##[endgroup]\n" + steps, window: len(steps) / 3, want: repositoryMonitorEvidenceRedactedLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines, cut := repositoryMonitorEvidenceSanitizedTailLines(tc.log, tc.window)
			if got := strings.Join(lines, "\n"); !cut || strings.TrimSpace(got) != tc.want {
				t.Fatalf("tail = %q (cut %v), want %q", got, cut, tc.want)
			}
		})
	}
	short := "FAIL)\n" + v[:4]
	if lines, cut := repositoryMonitorEvidenceSanitizedTailLines(short, len(short)); cut || strings.Join(lines, "\n") != short {
		t.Fatalf("log within the window = %q (cut %v), want it unchanged", lines, cut)
	}
}

func repositoryMonitorEvidenceTailTestFragments() []string {
	cases := repositoryMonitorEvidenceLeakCases()
	fragments := make([][]string, 0, len(cases)+1)
	fragments = append(fragments, []string{
		"--- FAIL: TestDeploy (0.01s)", "ok  example.com/pkg 0.12s", "make: *** [test] Error 1", "##[error]Process completed with exit code 1.",
		"", "   ", "config:", "  password: |", "    violet meadow", "  user: bot", "+ password: >-", "-   copper kettle", " next: value",
		"password: \"violet", "  amber forest\"", "token='copper", "  kettle'", "API_TOKEN=", "Authorization:", "Bearer", "  is", "secret is",
		"-----" + "BEGIN RSA PRIVATE KEY-----", "-----" + "END RSA PRIVATE KEY-----", "-----" + "BEGIN CERTIFICATE-----", "+ echo abc\\", "def\\", "ghi",
		"Ab3Cd5Ef7Gh9Jk2Lm4", "Q3xR9+/wQ3xR9+/wQ3xR9+/w", "x=", ":", "=", "\"", "'", "[", "cookie:", "session=abc123def456", "::add-mask::",
		"headers: {\"Authorization\": \"Basic", "dXNlcjpzZWNyZXQh\"}", "url: https://user:" + "pa55word@example.invalid/x", "))", "]]", "a",
	})
	for _, tc := range cases {
		fragments = append(fragments, strings.Split(tc.input, "\n"))
	}
	return slices.Concat(fragments...)
}

func TestRepositoryMonitorEvidenceTailIsNeverWeakerThanTheWholeLog(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(2048))
	fragments := repositoryMonitorEvidenceTailTestFragments()
	compared, kept := 0, 0
	for range 1000 {
		var b strings.Builder
		for range 20 + rng.Intn(120) {
			b.WriteString(fragments[rng.Intn(len(fragments))])
			b.WriteByte('\n')
		}
		log := strings.TrimSuffix(b.String(), "\n")
		window := 64 + rng.Intn(len(log))
		whole, _ := repositoryMonitorEvidenceSanitizedLines(log, len(log)+1)
		tail, _ := repositoryMonitorEvidenceSanitizedTailLines(log, window)
		if len(whole) == 1 && strings.Contains(log, "\n") || len(tail) == 1 && tail[0] == repositoryMonitorEvidenceRedactedLine {
			continue
		}
		if len(tail) > len(whole) {
			t.Fatalf("tail has %d lines, whole log %d:\n%s", len(tail), len(whole), log)
		}
		compared++
		offset := len(whole) - len(tail)
		for i, line := range tail {
			if line == repositoryMonitorEvidenceRedactedLine {
				continue
			}
			if line != whole[offset+i] {
				t.Fatalf("window %d line %d = %q, whole-log sanitizer gave %q:\n%s", window, offset+i, line, whole[offset+i], log)
			}
			kept++
		}
	}
	if compared < 300 || kept < 3000 {
		t.Fatalf("compared %d tails keeping %d lines; the generator no longer exercises the comparison", compared, kept)
	}
}

func TestRepositoryMonitorEvidenceTailCarriesTheJoinCheckBudget(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("abc\ndef\n", repositoryMonitorEvidenceSecretCheckBudget/4)
	tail := repositoryMonitorEvidenceTailTestHead(8) + "build step\nfinished\n--- FAIL: TestDeploy (0.01s)"
	whole, _ := repositoryMonitorEvidenceSanitizedLines(prefix+tail, len(prefix+tail)+1)
	lines, _ := repositoryMonitorEvidenceSanitizedTailLines(prefix+tail, len(tail))
	if slices.Contains(whole, "build step") || slices.Contains(lines, "build step") || slices.Contains(lines, "finished") {
		t.Fatalf("tail = %q, whole-log tail = %q; want lines withheld once the join check budget is spent", lines, whole[len(whole)-len(lines):])
	}
}
