package main

import (
    "context"
    "encoding/json"
    "io"
    "log/slog"
    "os"
    "path/filepath"
    "strings"
    "time"

    "github.com/modelcontextprotocol/go-sdk/mcp"
)

// auditLog writes one JSON line per tool call (ready for Loki / Grafana).
var auditLog *slog.Logger

// setupAuditLog writes to stderr AND a file: %USERPROFILE%\.mcp-infra-server\audit.jsonl
func setupAuditLog() (string, error) {
    home, err := os.UserHomeDir()
    if err != nil {
        return "", err
    }
    dir := filepath.Join(home, ".mcp-infra-server")
    if err := os.MkdirAll(dir, 0o700); err != nil {
        return "", err
    }
    path := filepath.Join(dir, "audit.jsonl")
    f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
    if err != nil {
        return "", err
    }
    // stderr only, never stdout: stdout is reserved for MCP messages.
    auditLog = slog.New(slog.NewJSONHandler(io.MultiWriter(os.Stderr, f), nil))
    return path, nil
}

// allowedTools reads MCP_ALLOWED_TOOLS. Deny by default: if it's empty, nothing is enabled.
func allowedTools() map[string]bool {
    allowed := map[string]bool{}
    for _, t := range strings.Split(os.Getenv("MCP_ALLOWED_TOOLS"), ",") {
        if t = strings.TrimSpace(t); t != "" {
            allowed[t] = true
        }
    }
    return allowed
}

// audited wraps a tool so every call is logged: tool, input, outcome, duration.
func audited[In, Out any](name string, h func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error)) func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error) {
    return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
        start := time.Now()
        res, out, err := h(ctx, req, in)

        outcome := "ok"
        if err != nil {
            outcome = "failed"
        } else if b, mErr := json.Marshal(out); mErr == nil {
            var m map[string]any
            if json.Unmarshal(b, &m) == nil {
                if e, ok := m["error"].(string); ok && e != "" {
                    outcome = "tool_error"
                }
            }
        }

        input, _ := json.Marshal(in)
        auditLog.Info("tool_call",
            "tool", name,
            "input", json.RawMessage(input),
            "outcome", outcome,
            "duration_ms", time.Since(start).Milliseconds(),
        )
        return res, out, err
    }
}
