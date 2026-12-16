package main

import (
    "context"
    "io"
    "log"
    "net/http"
    "time"

    "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The ONLY URL this tool can call. Fixed in code, not chosen by the AI.
const healthURL = "https://tm.labs.sufyaanmoalim.co.uk/health"

// What the tool takes in. Nothing: Claude can't pass a URL.
type HealthInput struct{}

// What the tool gives back to Claude.
type HealthOutput struct {
    URL        string `json:"url"`
    Healthy    bool   `json:"healthy"`
    StatusCode int    `json:"status_code,omitempty"`
    Body       string `json:"body,omitempty"`
    LatencyMs  int64  `json:"latency_ms"`
    Error      string `json:"error,omitempty"`
}

// The tool itself: curl /health and report back.
func getServiceHealth(ctx context.Context, req *mcp.CallToolRequest, in HealthInput) (*mcp.CallToolResult, HealthOutput, error) {
    out := HealthOutput{URL: healthURL}
    client := &http.Client{Timeout: 5 * time.Second}

    start := time.Now()
    resp, err := client.Get(healthURL)
    out.LatencyMs = time.Since(start).Milliseconds()

    if err != nil {
        out.Error = "site unreachable: " + err.Error()
        return nil, out, nil
    }
    defer resp.Body.Close()

    body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
    out.StatusCode = resp.StatusCode
    out.Body = string(body)
    out.Healthy = resp.StatusCode == http.StatusOK
    return nil, out, nil
}

func main() {
    server := mcp.NewServer(&mcp.Implementation{
        Name:    "mcp-infra-server",
        Version: "v0.1.0",
    }, nil)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "get_service_health",
        Description: "Checks whether the live ECS web app (tm.labs.sufyaanmoalim.co.uk) is up by calling its /health endpoint. Returns status code, latency and whether it is healthy.",
    }, getServiceHealth)

    // log writes to stderr. stdout is reserved for MCP messages.
    log.Println("mcp-infra-server starting on stdio")

    if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
        log.Fatal(err)
    }
}
