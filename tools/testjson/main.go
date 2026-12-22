// Command testjson reads `go test -json` events and enforces the gate's skip
// policy.
//
// A green test run must mean the required tests actually ran. The usual failure
// modes are quiet: a test that skips itself when a tool is missing, a package
// that matched no tests at all, or a wrapper that silently fell back to another
// toolchain. `go test` exits 0 in all three cases. This command reads the event
// stream and fails on:
//
//   - a failing test (go test would too, but the summary here is one line)
//   - a skipped test that is not in the reviewed allowlist
//   - a layer that produced no test events at all
//
// The allowlist is a file of "<test name> <reason>" lines. It exists so an
// intentional, reviewed skip stays possible; it is not a blanket excuse, and a
// new undocumented skip fails the gate.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

type event struct {
	Action  string
	Package string
	Test    string
	Output  string
	Elapsed float64
}

func main() {
	layer := flag.String("layer", "tests", "name of the layer being checked")
	allowlistPath := flag.String("allowlist", "", "file of '<test name> <reason>' lines that may skip")
	maxFailures := flag.Int("max-failures", 5, "how many failure details to print")
	flag.Parse()

	allowed := map[string]string{}
	if *allowlistPath != "" {
		if err := loadAllowlist(*allowlistPath, allowed); err != nil {
			fmt.Fprintf(os.Stderr, "testjson: %v\n", err)
			os.Exit(2)
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var failures, skips, passes int
	var events int
	var unexpectedSkips []string
	var allowedSkips []string
	var failureDetails []string
	var recentOutput []string
	var emptyPackages []string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			// Non-JSON output (a build error, or a wrapper's own message) is
			// printed verbatim: it is the most useful thing on failure.
			if line != "" {
				failureDetails = append(failureDetails, line)
			}
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			failureDetails = append(failureDetails, "unparseable test event: "+line)
			continue
		}
		switch ev.Action {
		case "run":
			events++
		case "pass":
			if ev.Test != "" {
				passes++
			}
		case "fail":
			failures++
			subject := ev.Package
			if ev.Test != "" {
				subject = ev.Package + " " + ev.Test
			}
			failureDetails = append(failureDetails, "FAIL "+subject)
			failureDetails = append(failureDetails, lastLines(recentOutput, 15)...)
		case "skip":
			if ev.Test == "" {
				// go test reports a package with no test files this way. That is
				// not a skipped test; it is listed so a package that lost its
				// tests is at least visible.
				emptyPackages = append(emptyPackages, ev.Package)
				continue
			}
			skips++
			name := ev.Test
			if reason, ok := allowed[name]; ok {
				allowedSkips = append(allowedSkips, fmt.Sprintf("%s (%s)", name, reason))
				continue
			}
			unexpectedSkips = append(unexpectedSkips, name)
			failureDetails = append(failureDetails, "UNEXPECTED SKIP "+name)
		case "output":
			line := strings.TrimRight(ev.Output, "\n")
			if line == "" {
				continue
			}
			recentOutput = append(recentOutput, line)
			if len(recentOutput) > 200 {
				recentOutput = recentOutput[len(recentOutput)-200:]
			}
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "testjson: reading events: %v\n", err)
		os.Exit(2)
	}

	if events == 0 {
		fmt.Fprintf(os.Stderr, "testjson: %s: no test events at all; the layer did not run\n", *layer)
		printDetails(failureDetails, *maxFailures)
		os.Exit(1)
	}

	fmt.Printf("%s: %d passed, %d failed, %d skipped (%d allowed)\n", *layer, passes, failures, skips, len(allowedSkips))
	if len(emptyPackages) > 0 {
		sort.Strings(emptyPackages)
		fmt.Printf("  no test files: %s\n", strings.Join(emptyPackages, ", "))
	}
	sort.Strings(allowedSkips)
	for _, entry := range allowedSkips {
		fmt.Printf("  allowed skip: %s\n", entry)
	}

	if len(unexpectedSkips) > 0 {
		fmt.Fprintf(os.Stderr, "\n%s: %d undocumented skip(s); a green run must mean the tests ran:\n", *layer, len(unexpectedSkips))
		sort.Strings(unexpectedSkips)
		for _, name := range unexpectedSkips {
			fmt.Fprintf(os.Stderr, "  %s\n", name)
		}
		fmt.Fprintf(os.Stderr, "\nIf the skip is genuine, add it to the allowlist with its reason:\n")
		fmt.Fprintf(os.Stderr, "  echo '%s <reason it cannot run here>' >> scripts/test-skip-allowlist.txt\n", unexpectedSkips[0])
	}
	if failures > 0 {
		fmt.Fprintf(os.Stderr, "\n%s: %d test(s) failed\n", *layer, failures)
		printDetails(failureDetails, *maxFailures)
	}

	if failures > 0 || len(unexpectedSkips) > 0 {
		os.Exit(1)
	}
}

func lastLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

func printDetails(details []string, max int) {
	if len(details) > max {
		details = details[len(details)-max:]
	}
	for _, detail := range details {
		fmt.Fprintln(os.Stderr, detail)
	}
}

func loadAllowlist(path string, into map[string]string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, reason, ok := strings.Cut(line, " ")
		if !ok || strings.TrimSpace(reason) == "" {
			return fmt.Errorf("%s: %q needs a reason, e.g. '<TestName> why it cannot run here'", path, line)
		}
		into[name] = strings.TrimSpace(reason)
	}
	return scanner.Err()
}
