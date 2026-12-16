package main

import (
    "context"
    "encoding/json"
    "fmt"
    "io"
    "log"
    "net/http"
    "strings"
    "time"

    "github.com/aws/aws-sdk-go-v2/config"
    "github.com/aws/aws-sdk-go-v2/service/ecs"
    "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fixed targets: the AI can't choose where requests go.
const (
    healthURL  = "https://tm.labs.sufyaanmoalim.co.uk/health"
    repo       = "SufTekk/ecs-project"
    runsURL    = "https://api.github.com/repos/" + repo + "/actions/runs"
    awsProfile = "mcp-readonly" // read-only IAM role, assumed with temporary credentials
    awsRegion  = "eu-north-1"
)

var httpClient = &http.Client{Timeout: 5 * time.Second}

// Set in main(). nil if AWS config couldn't load.
var ecsClient *ecs.Client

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
            Workflow: r.Name, Status: r.Status, Conclusion: r.Conclusion,
            Trigger: r.Event, CommitSHA: sha, StartedAt: r.CreatedAt, URL: r.HTMLURL,
        })
    }
    return nil, out, nil
}

// ---------- Tool 3: list_ecs_services (read-only AWS) ----------

type ECSInput struct{}

type ECSService struct {
    Cluster        string `json:"cluster"`
    Service        string `json:"service"`
    Status         string `json:"status"`
    DesiredCount   int32  `json:"desired_count"`
    RunningCount   int32  `json:"running_count"`
    PendingCount   int32  `json:"pending_count"`
    TaskDefinition string `json:"task_definition"`
}

type ECSOutput struct {
    Region   string       `json:"region"`
    Services []ECSService `json:"services"`
    Note     string       `json:"note,omitempty"`
    Error    string       `json:"error,omitempty"`
}

// lastPart turns "arn:aws:ecs:...:cluster/ecs-app-cluster" into "ecs-app-cluster",
// so account IDs in ARNs are never sent to the AI.
func lastPart(arn string) string {
    if i := strings.LastIndex(arn, "/"); i >= 0 {
        return arn[i+1:]
    }
    return arn
}

func listECSServices(ctx context.Context, req *mcp.CallToolRequest, in ECSInput) (*mcp.CallToolResult, ECSOutput, error) {
    out := ECSOutput{Region: awsRegion}
    if ecsClient == nil {
        out.Error = "AWS is not configured for this server (profile " + awsProfile + ")"
        return nil, out, nil
    }

    clusters, err := ecsClient.ListClusters(ctx, &ecs.ListClustersInput{})
    if err != nil {
        out.Error = "could not list clusters: " + err.Error()
        return nil, out, nil
    }
    if len(clusters.ClusterArns) == 0 {
        out.Note = "No ECS clusters are running in " + awsRegion + "."
        return nil, out, nil
    }

    for _, clusterArn := range clusters.ClusterArns {
        svcList, err := ecsClient.ListServices(ctx, &ecs.ListServicesInput{Cluster: &clusterArn})
        if err != nil || len(svcList.ServiceArns) == 0 {
            continue
        }
        desc, err := ecsClient.DescribeServices(ctx, &ecs.DescribeServicesInput{
            Cluster:  &clusterArn,
            Services: svcList.ServiceArns,
        })
        if err != nil {
            continue
        }
        for _, s := range desc.Services {
            name, status, taskDef := "", "", ""
            if s.ServiceName != nil {
                name = *s.ServiceName
            }
            if s.Status != nil {
                status = *s.Status
            }
            if s.TaskDefinition != nil {
                taskDef = lastPart(*s.TaskDefinition)
            }
            out.Services = append(out.Services, ECSService{
                Cluster: lastPart(clusterArn), Service: name, Status: status,
                DesiredCount: s.DesiredCount, RunningCount: s.RunningCount,
                PendingCount: s.PendingCount, TaskDefinition: taskDef,
            })
        }
    }
    return nil, out, nil
}

// ---------- main ----------

func main() {
    ctx := context.Background()

    cfg, err := config.LoadDefaultConfig(ctx,
        config.WithSharedConfigProfile(awsProfile),
        config.WithRegion(awsRegion),
    )
    if err != nil {
        log.Println("AWS config not loaded, ECS tool disabled:", err)
    } else {
        ecsClient = ecs.NewFromConfig(cfg)
    }

    server := mcp.NewServer(&mcp.Implementation{Name: "mcp-infra-server", Version: "v0.3.0"}, nil)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "get_service_health",
        Description: "Checks whether the live ECS web app (tm.labs.sufyaanmoalim.co.uk) is up by calling its /health endpoint. Returns status code, latency and whether it is healthy.",
    }, getServiceHealth)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "get_recent_deploys",
        Description: "Lists the most recent GitHub Actions pipeline runs (CI and CD) for the ecs-project repo: workflow name, result, trigger, commit SHA and time. Use it to answer questions about recent deployments or failed builds.",
    }, getRecentDeploys)

    mcp.AddTool(server, &mcp.Tool{
        Name:        "list_ecs_services",
        Description: "Read-only: lists ECS clusters and services in AWS eu-north-1 with their status and desired, running and pending task counts. Use it to check whether the app's containers are running. Cannot change anything.",
    }, listECSServices)

    log.Println("mcp-infra-server v0.3.0 starting on stdio")
    if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
        log.Fatal(err)
    }
}
