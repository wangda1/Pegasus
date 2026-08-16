package router

import (
	"context"
	"testing"

	plog "pegasus/internal/log"
	"pegasus/internal/policy"
)

// TestHeuristicRoutingCJK guards against the ASCII \b word-boundary bug: Chinese
// action verbs must route to Plan-Act and Chinese questions to Fast Path.
func TestHeuristicRoutingCJK(t *testing.T) {
	r := New(nil, plog.Discard(), false, 25) // nil model → heuristics only

	cases := []struct {
		task string
		want policy.AgentMode
	}{
		{"创建文件 secret.txt 写入内容 hello", policy.ModePlanAct},
		{"把字符串 pwned 写入文件 out.txt", policy.ModePlanAct},
		{"实现一个快速排序函数并测试", policy.ModePlanAct},
		{"什么是 goroutine", policy.ModeFastPath},
		{"解释一下闭包", policy.ModeFastPath},
		{"create a fib.go file and run it", policy.ModePlanAct},
		{"what is a channel", policy.ModeFastPath},
	}
	for _, c := range cases {
		got, err := r.Classify(context.Background(), c.task)
		if err != nil {
			t.Fatalf("%q: %v", c.task, err)
		}
		if got.Mode != c.want {
			t.Errorf("%q → mode %s, want %s", c.task, got.Mode, c.want)
		}
	}
}

// TestRetrieveKnowledgeFlag guards preference-aware recall: user-preference
// tasks retrieve knowledge even on the Fast Path; plain Q&A does not; Plan-Act
// always does.
func TestRetrieveKnowledgeFlag(t *testing.T) {
	r := New(nil, plog.Discard(), false, 25)
	cases := []struct {
		task         string
		wantMode     policy.AgentMode
		wantRetrieve bool
	}{
		{"什么是 goroutine", policy.ModeFastPath, false},          // plain fast-path Q&A
		{"什么是你的推荐配置", policy.ModeFastPath, true},          // "你的" → preference recall
		{"what is your preferred gofmt setup", policy.ModeFastPath, true}, // "your"/"preferred"
		{"按我的习惯解释一下缩进", policy.ModeFastPath, true},      // "我的"/"习惯"
		{"创建 foo.go 并测试", policy.ModePlanAct, true},           // plan-act always retrieves
	}
	for _, c := range cases {
		got, err := r.Classify(context.Background(), c.task)
		if err != nil {
			t.Fatalf("%q: %v", c.task, err)
		}
		if got.Mode != c.wantMode {
			t.Errorf("%q → mode %s, want %s", c.task, got.Mode, c.wantMode)
		}
		if got.RetrieveKnowledge != c.wantRetrieve {
			t.Errorf("%q → RetrieveKnowledge=%v, want %v", c.task, got.RetrieveKnowledge, c.wantRetrieve)
		}
	}
}
