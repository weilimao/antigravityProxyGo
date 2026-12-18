package hosting

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGojaPreScriptRunner_BooleanAndObjectReturn(t *testing.T) {
	runner := NewGojaPreScriptRunner(nil, 2*time.Second)
	input := PreScriptContext{
		TaskID:        1,
		TaskName:      "Check Bugs",
		WorkspacePath: t.TempDir(),
		TriggerSource: "timer",
	}

	resTrue := runner.Run(context.Background(), `
		console.log("checking", ctx.taskName);
		return true;
	`, input)
	if !resTrue.Proceed || resTrue.Error != "" {
		t.Fatalf("expected proceed=true, got %+v", resTrue)
	}
	if len(resTrue.Logs) != 1 || resTrue.Logs[0] != "checking Check Bugs" {
		t.Fatalf("unexpected logs: %+v", resTrue.Logs)
	}

	resFalse := runner.Run(context.Background(), `return false;`, input)
	if resFalse.Proceed || resFalse.Error != "" {
		t.Fatalf("expected proceed=false without error, got %+v", resFalse)
	}

	resObj := runner.Run(context.Background(), `
		return { proceed: false, reason: "当前没有状态为新的 Bug 单" };
	`, input)
	if resObj.Proceed || resObj.Error != "" || resObj.Reason != "当前没有状态为新的 Bug 单" {
		t.Fatalf("unexpected object return result: %+v", resObj)
	}

	resUndefined := runner.Run(context.Background(), `const a = 1 + 1;`, input)
	if resUndefined.Proceed || resUndefined.Error != "" {
		t.Fatalf("expected undefined return to skip without error, got %+v", resUndefined)
	}

	resInvalidType := runner.Run(context.Background(), `return 123;`, input)
	if resInvalidType.Proceed || resInvalidType.Error == "" {
		t.Fatalf("expected error on non-boolean return, got %+v", resInvalidType)
	}
}

func TestGojaPreScriptRunner_HTTPGetAndPost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bugs":
			if r.Header.Get("X-Token") != "secret-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"total":2,"items":[{"id":101},{"id":102}]}`))
		case "/check":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["projectId"] == float64(20) {
				_, _ = w.Write([]byte(`{"hasNew":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"hasNew":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	runner := NewGojaPreScriptRunner(srv.Client(), 3*time.Second)
	input := PreScriptContext{WorkspacePath: t.TempDir()}

	resGet := runner.Run(context.Background(), `
		const res = http.get("`+srv.URL+`/bugs", { "X-Token": "secret-123" });
		const data = res.json();
		console.log("bug total:", data.total);
		return res.ok && data.total > 0;
	`, input)
	if !resGet.Proceed || resGet.Error != "" {
		t.Fatalf("expected HTTP GET check to proceed, got %+v", resGet)
	}

	resPost := runner.Run(context.Background(), `
		const res = http.post("`+srv.URL+`/check", { projectId: 20 });
		return res.ok && res.json().hasNew === true;
	`, input)
	if !resPost.Proceed || resPost.Error != "" {
		t.Fatalf("expected HTTP POST check to proceed, got %+v", resPost)
	}
}

func TestGojaPreScriptRunner_FSAndTimeoutInterrupt(t *testing.T) {
	ws := t.TempDir()
	flagFile := filepath.Join(ws, "TODO.txt")
	if err := os.WriteFile(flagFile, []byte("BUG-20"), 0644); err != nil {
		t.Fatalf("write temp file failed: %v", err)
	}

	runner := NewGojaPreScriptRunner(nil, 150*time.Millisecond)
	input := PreScriptContext{WorkspacePath: ws}

	resFS := runner.Run(context.Background(), `
		if (!fs.exists("TODO.txt")) return false;
		const content = fs.readText("TODO.txt");
		return content.indexOf("BUG-20") >= 0;
	`, input)
	if !resFS.Proceed || resFS.Error != "" {
		t.Fatalf("expected fs check to proceed, got %+v", resFS)
	}

	resTimeout := runner.Run(context.Background(), `
		while (true) {}
		return true;
	`, input)
	if resTimeout.Proceed || !strings.Contains(resTimeout.Error, "超时") {
		t.Fatalf("expected timeout error on infinite loop, got %+v", resTimeout)
	}
}

func TestGojaPreScriptRunner_DataPayloadAndPromptInjection(t *testing.T) {
	runner := NewGojaPreScriptRunner(nil, 2*time.Second)
	input := PreScriptContext{WorkspacePath: t.TempDir()}

	res := runner.Run(context.Background(), `
		return {
			proceed: true,
			reason: "发现 2 条新 Bug",
			data: [
				{ id: 101, title: "登录空指针" },
				{ id: 102, title: "导出乱码" }
			]
		};
	`, input)
	if !res.Proceed || res.Error != "" {
		t.Fatalf("expected proceed=true, got %+v", res)
	}
	if res.Data == nil || !strings.Contains(res.OutputText, "登录空指针") || !strings.Contains(res.OutputText, "102") {
		t.Fatalf("expected formatted data in OutputText, got data=%+v outputText=%q", res.Data, res.OutputText)
	}

	// 验证默认末尾追加
	appended := BuildPromptWithPreScriptResult("请处理以下新 Bug：", res)
	if !strings.HasPrefix(appended, "请处理以下新 Bug：") || !strings.Contains(appended, "登录空指针") {
		t.Fatalf("unexpected appended prompt: %q", appended)
	}

	// 验证占位符原地替换
	replaced := BuildPromptWithPreScriptResult("项目 Bug 清单：\n{{scriptResult}}\n修复后请跑单测。", res)
	if strings.Contains(replaced, "{{scriptResult}}") || !strings.Contains(replaced, "导出乱码") || !strings.HasSuffix(replaced, "修复后请跑单测。") {
		t.Fatalf("unexpected placeholder-replaced prompt: %q", replaced)
	}

	// 验证包含多个自定义业务字段时全部保留
	resMulti := runner.Run(context.Background(), `
		return { proceed: true, projectId: 20, bugs: ["B-1", "B-2"] };
	`, input)
	if !resMulti.Proceed || !strings.Contains(resMulti.OutputText, "projectId") || !strings.Contains(resMulti.OutputText, "B-2") {
		t.Fatalf("expected all extra fields in OutputText, got %q", resMulti.OutputText)
	}
}
