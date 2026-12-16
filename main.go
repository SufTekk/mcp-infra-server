package main

import (
    "context"
    "encoding/json"
    "fmt"
    "io"
    "log"
    "net/http"
    "time"

    "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fixed targets: the AI can't choose where requests go.
const (
    healthURL = "https://tm.labs.sufyaanmoalim.co.uk/health"
    repo      = "SufTekk/ecs-project"
    runsURL   = "https://api.github.com/repos/" + repo + "/actions/runs"
)

// One shared HTTP client with a timeout so a tool never hangs Claude.
var httpClient = &http.Client{Timeout: 5 * time.Second}

// ---------- Tool 1: get_service_health ----------

type HealthInput struct{}

type HealthOutput struct {
    URL        string `json:"url"`
    Healthy    bool   `json:"healthy"`
    StatusCode int    `json:"status_code,omitempty"`
    Body       string `json:"body,omitempty"`
    LatencyMs  int64  `json:"latency_ms"`
    Error      string `json:"error,omitempty"`
}

func getServiceHealth(ctx context.Context, req *mcp.CallToolRequest, in HealthInput) (*mcp.CallToolResult, HealthOutput, error) {
    out := HealthOutput{URL: healthURL}

    start := time.Now()
    resp, err := httpClient.Get(healthURL)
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

// ---------- Tool 2: get_recent_deploys ----------

type DeploysInput struct {
    Limit int `json:"limit,omitempty" jsonschema:"how many recent pipeline runs to return, 1 to 10 (default 5)"`
}

type Run struct {
    Workflow   string `json:"workflow"`
    Status     string `json:"status"`
    Conclusion string `json:"conclusion"`
    Trigger    string `json:"trigger"`
    CommitSHA  string `json:"commit_sha"`
    StartedAt  string `json:"started_at"`
    URL        string `json:"url"`
}

type DeploysOutput struct {
    Repo  string `json:"repo"`
    Runs  []Run  `json:"runs"`
    Error string `json:"error,omitempty"`
}

func getRecentDeploys(ctx context.Context, req *mcp.CallToolRequest, in DeploysInput) (*mcp.CallToolResult, DeploysOutput, error) {
    out := DeploysOutput{Repo: repo}

    // Validate input: never trust what the AI sends.
    limit := in.Limit
    if limit < 1 {
        limit = 5
    }
    if limit > 10 {
        limit = 10
    }

    httpReq, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s?per_page=%d", runsURL, limit), nil)
    if err != nil {
        out.Error = err.Error()
        return nil, out, nil
    }
    httpReq.Header.Set("Accept", "application/vnd.github+json")
    httpReq.Header.Set("User-Agent", "mcp-infra-server")

    resp, err := httpClient.Do(httpReq)
    if err != nil {
        out.Error = "GitHub unreachable: " + err.Error()
        return nil, out, nil
    }
    defer resp.Body.Close()

    if resp.StatusCode != http.StatusOK {
        out.Error = fmt.Sprintf("GitHub API returned %d", resp.StatusCode)
        return nil, out, nil
    }

    var data struct {
        WorkflowRuns []struct {
            Name       string `json:"name"`
            Status     string `json:"status"`
            Conclusion string `json:"conclusion"`
            Event      string `json:"event"`
            HeadSHA    string `json:"head_sha"`
            CreatedAt  string `json:"created_at"`
            HTMLURL    string `json:"html_url"`
        } `json:"workflow_runs"`
    }
    if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
        out.Error = "could not read GitHub response: " + err.Error()
        return nil, out, nil
    }

    for _, r := range data.WorkflowRuns {
        sha := r.HeadSHA
        if len(sha) > 7 {
            sha = sha[:7]
        }
        out.Runs = append(out.Runs, Run{
            Workflow:   r.Name,
            Status:     r.Status,
            Conclusion: r.Conclusion,
            Trigger:    r.Event,
            CommitSHA:  sha,
            StartedAt:  r.CreatedAt,
            URL:        r.HTMLURL,
        })
    }
    return nil, out, nil
}

// ---------- main ----------

func main() {
    server := mcp.NewServer(&mcp.Implementation{
        Name:    "mcp-infra-server",
        Version: "v0.2.0",
    }, nil)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "get_service_health",
        Description: "Checks whether the live ECS web app (tm.labs.sufyaanmoalim.co.uk) is up by calling its /health endpoint. Returns status code, latency and whether it is healthy.",
    }, getServiceHealth)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "get_recent_deploys",
        Description: "Lists the most recent GitHub Actions pipeline runs (CI and CD) for the ecs-project repo: workflow name, result, trigger, commit SHA and time. Use it to answer questions about recent deployments or failed builds.",
    }, getRecentDeploys)

    log.Println("mcp-infra-server v0.2.0 starting on stdio")
    if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
        log.Fatal(err)
    }
}
