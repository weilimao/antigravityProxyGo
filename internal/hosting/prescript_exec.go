package hosting

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dop251/goja"
)

func jsExecCommand(vm *goja.Runtime, execCtx context.Context, workspacePath string, args []goja.Value) goja.Value {
	if len(args) == 0 {
		panic(vm.NewTypeError("exec requires a command argument"))
	}
	cmdName := strings.TrimSpace(args[0].String())
	if cmdName == "" {
		panic(vm.NewTypeError("exec command cannot be empty"))
	}

	var cmdArgs []string
	if len(args) > 1 && !goja.IsUndefined(args[1]) && !goja.IsNull(args[1]) {
		exported := args[1].Export()
		if slice, ok := exported.([]any); ok {
			for _, item := range slice {
				cmdArgs = append(cmdArgs, fmt.Sprint(item))
			}
		}
	}

	workDir := workspacePath
	if len(args) > 2 && !goja.IsUndefined(args[2]) && !goja.IsNull(args[2]) {
		if opts, ok := args[2].Export().(map[string]any); ok {
			if cwd, ok := opts["cwd"].(string); ok && strings.TrimSpace(cwd) != "" {
				workDir = resolveSandboxPath(workspacePath, cwd)
			}
		}
	}

	cmd := exec.CommandContext(execCtx, cmdName, cmdArgs...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	var stdoutBuf, stderrBuf limitedBuffer
	stdoutBuf.limit = maxPreScriptCmdOutput
	stderrBuf.limit = maxPreScriptCmdOutput
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()
	exitCode := 0
	errText := ""
	if err != nil {
		errText = err.Error()
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	outObj := vm.NewObject()
	_ = outObj.Set("ok", err == nil)
	_ = outObj.Set("code", exitCode)
	_ = outObj.Set("stdout", stdoutBuf.String())
	_ = outObj.Set("stderr", stderrBuf.String())
	_ = outObj.Set("error", errText)
	return outObj
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

func resolveSandboxPath(workspacePath, rawPath string) string {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" {
		return ""
	}
	if filepath.IsAbs(cleaned) {
		return filepath.Clean(cleaned)
	}
	if strings.TrimSpace(workspacePath) == "" {
		return filepath.Clean(cleaned)
	}
	return filepath.Join(workspacePath, cleaned)
}
