package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// envNoConfirm, when set to any non-empty value, auto-approves all
// confirmation prompts (for CI and scripted use).
const envNoConfirm = "DFBENCH_NO_CONFIRM"

// promptConfirm prints message, waits for a y/N answer on in, and
// returns true only for an explicit yes. The prompt is skipped when yes
// is true or DFBENCH_NO_CONFIRM is set.
func promptConfirm(w io.Writer, in io.Reader, message string, yes bool) bool {
	if yes {
		return true
	}
	if v := strings.TrimSpace(os.Getenv(envNoConfirm)); v != "" {
		fmt.Fprintln(w, "  (DFBENCH_NO_CONFIRM set; proceeding without confirmation)")
		return true
	}
	fmt.Fprint(w, message)
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	// Piped stdin doesn't echo the user's Enter, so emit the newline
	// here; otherwise the caller's next line runs on the prompt line.
	if f, ok := in.(*os.File); ok && !term.IsTerminal(int(f.Fd())) {
		fmt.Fprintln(w)
	}
	if err != nil {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}
