package addonzip

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strings"
	"time"
)

// ErrChecker distinguishes an operational failure from an author's mistake.
var ErrChecker = errors.New("Lua syntax checker unavailable")

// CheckLua parses source in a previously inspected ZIP. Never use the game,
// a Lua interpreter, or an uploaded path as the command. Run each file as a
// separate chunk so line numbers are local and scripts can't mask one another.
func CheckLua(ctx context.Context, data []byte) (int, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	count, total := 0, 0
	for _, f := range z.File {
		if !strings.EqualFold(path.Ext(f.Name), ".lua") {
			continue
		}
		if f.UncompressedSize64 > maxScanFile || f.UncompressedSize64 > uint64(maxScanTotal-total) {
			return 0, fmt.Errorf("%s: keep each Lua file under 4 MiB and all Lua files together under 40 MiB", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			return 0, fmt.Errorf("%s: cannot open the Lua file. Rebuild the ZIP", f.Name)
		}
		source, err := io.ReadAll(io.LimitReader(r, maxScanFile+1))
		r.Close()
		if err != nil || uint64(len(source)) != f.UncompressedSize64 {
			return 0, fmt.Errorf("%s: cannot read the Lua file. Rebuild the ZIP", f.Name)
		}
		total += len(source)
		if err := parseLua(ctx, bytes.TrimPrefix(source, []byte("\xef\xbb\xbf"))); err != nil {
			return 0, fmt.Errorf("%s: %w", f.Name, err)
		}
		count++
	}
	return count, nil
}

func parseLua(ctx context.Context, source []byte) error {
	// Lua 5.1's file loader accepts bytecode and may skip a # line before
	// detecting it. Never let binary chunks reach the compiler.
	if len(source) > 0 && (source[0] == 0x1b || source[0] == '#') || bytes.IndexByte(source, 0) >= 0 {
		return errors.New("upload plain Lua 5.1 source without a script header or compiled bytecode")
	}
	cmd := exec.CommandContext(ctx, "luac5.1", "-p", "-")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(source)
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	err := cmd.Run()
	if err == nil {
		return nil
	}
	_, message, ok := strings.Cut(diagnostic.String(), ": stdin:")
	line, problem, hasLine := strings.Cut(message, ": ")
	if !ok || !hasLine || ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		return fmt.Errorf("%w: %v", ErrChecker, err)
	}
	problem = strings.Join(strings.Fields(problem), " ")
	if len(problem) > 300 {
		problem = problem[:300] + "…"
	}
	hint := "Check this line and the previous one for a missing value, comma or closing bracket."
	switch {
	case strings.Contains(problem, "'end' expected"):
		hint = "Close the indicated block with end."
	case strings.Contains(problem, "'then' expected"):
		hint = "Add then after the condition."
	case strings.Contains(problem, "unfinished string") || strings.Contains(problem, "unfinished long"):
		hint = "Close the string or comment with the matching quote or bracket."
	case strings.Contains(problem, "expected (to close"):
		hint = "Match the closing delimiter with the opening one on the indicated line."
	}
	return fmt.Errorf("line %s: %s. %s", line, problem, hint)
}
