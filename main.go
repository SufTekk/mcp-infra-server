package main

import (
    "context"
    "log"

    "github.com/aws/aws-sdk-go-v2/config"
    "github.com/aws/aws-sdk-go-v2/service/ecs"
    "github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
    ctx := context.Background()

    auditPath, err := setupAuditLog()
    if err != nil {
        log.Fatal("could not set up audit log: ", err)
    }

    cfg, err := config.LoadDefaultConfig(ctx,
        config.WithSharedConfigProfile(awsProfile),
        config.WithRegion(awsRegion),
    )
    if err != nil {
        auditLog.Warn("aws_config_not_loaded", "error", err.Error())
    } else {
        ecsClient = ecs.NewFromConfig(cfg)
    }

    server := mcp.NewServer(&mcp.Implementation{Name: "mcp-infra-server", Version: "v0.4.0"}, nil)
    allowed := allowedTools()

    // Each tool is only registered if it's on the allowlist.
    if allowed["get_service_health"] {
        mcp.AddTool(server, &mcp.Tool{
            Name:        "get_service_health",
            Description: "Checks whether the live ECS web app (tm.labs.sufyaanmoalim.co.uk) is up by calling its /health endpoint. Returns status code, latency and whether it is healthy.",
        }, audited("get_service_health", getServiceHealth))
    }
    if allowed["get_recent_deploys"] {
        mcp.AddTool(server, &mcp.Tool{
            Name:        "get_recent_deploys",
            Description: "Lists the most recent GitHub Actions pipeline runs (CI and CD) for the ecs-project repo: workflow name, result, trigger, commit SHA and time. Use it to answer questions about recent deployments or failed builds.",
        }, audited("get_recent_deploys", getRecentDeploys))
    }
    if allowed["list_ecs_services"] {
        mcp.AddTool(server, &mcp.Tool{
            Name:        "list_ecs_services",
            Description: "Read-only: lists ECS clusters and services in AWS eu-north-1 with their status and desired, running and pending task counts. Use it to check whether the app's containers are running. Cannot change anything.",
        }, audited("list_ecs_services", listECSServices))
    }

    enabled := []string{}
    for name := range allowed {
        enabled = append(enabled, name)
    }
    auditLog.Info("server_start", "version", "v0.4.0", "enabled_tools", enabled, "audit_file", auditPath)

    if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
        auditLog.Error("server_stopped", "error", err.Error())
        log.Fatal(err)
    }
}
