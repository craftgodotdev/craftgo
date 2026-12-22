package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/craftgodotdev/craftgo/pkg/server"

	"github.com/craftgodotdev/craftgo/example/taskflow/internal/middleware"
	"github.com/craftgodotdev/craftgo/example/taskflow/internal/types/project"
	"github.com/craftgodotdev/craftgo/example/taskflow/internal/types/shared"
	"github.com/craftgodotdev/craftgo/example/taskflow/internal/types/tasks"
	"github.com/craftgodotdev/craftgo/example/taskflow/internal/wiring"
	"github.com/craftgodotdev/craftgo/example/taskflow/svccontext"
)

// bootServer serves the design's routes on svc, the services' and the
// assistant's, and returns the URL they start with.
func bootServer(t *testing.T, svc *svccontext.ServiceContext) string {
	t.Helper()
	svc.AccessLog = middleware.NewAccessLogMiddleware()
	svc.AdminOnly = middleware.NewAdminOnlyMiddleware()
	svc.AuthRequired = middleware.NewAuthRequiredMiddleware()
	svc.RateLimit = middleware.NewRateLimitMiddleware()
	svc.RequestID = middleware.NewRequestIDMiddleware()
	srv := server.New(svc)
	if _, err := wiring.Register(t.Context(), srv, svc); err != nil {
		t.Fatalf("wire services: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts.URL + "/api"
}

// connect returns a session of an AI client with the assistant under api.
func connect(t *testing.T, api string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "taskflow-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: api + "/mcp/assistant"}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// callTool calls a tool with the JSON arguments a model sends and decodes the
// JSON it reads. A failed call is no error of CallTool: the result says that it
// failed, and its text why.
func callTool[T any](t *testing.T, session *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		t.Fatalf("%s failed: %s", name, text)
	}
	var answer T
	if err := json.Unmarshal([]byte(text), &answer); err != nil {
		t.Fatalf("%s answered %s: %v", name, text, err)
	}
	return answer
}

// The assistant and the HTTP API are routes of one server over the same logic:
// a task the tools add and finish is what the API returns, and it reaches the
// activity feed as it does from a POST and a PATCH.
func TestAssistantChangesWhatTheAPIReturns(t *testing.T) {
	svc, transport := bootEvents(t)
	api := bootServer(t, svc)
	session := connect(t, api)

	if _, err := svc.Store.CreateProject(&project.CreateProjectReq{Key: "apollo", Name: "Apollo"}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	projects := callTool[shared.Page[project.Project]](t, session, "find_projects", map[string]any{"name": "apol"})
	if len(projects.Items) != 1 {
		t.Fatalf("find_projects = %+v, want the one project", projects)
	}
	id := projects.Items[0].ID
	added := callTool[tasks.Task](t, session, "add_task", map[string]any{"projectId": id, "title": "ship the tools"})
	open := callTool[shared.Page[tasks.Task]](t, session, "find_tasks", map[string]any{"projectId": id, "status": "todo"})
	if len(open.Items) != 1 || open.Items[0].ID != added.ID {
		t.Fatalf("find_tasks = %+v, want the task just added", open)
	}
	callTool[tasks.Task](t, session, "move_task", map[string]any{"taskId": added.ID, "status": "done"})

	res, err := http.Get(api + "/projects/v1/" + string(id) + "/tasks/" + string(added.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var task tasks.Task
	if err := json.NewDecoder(res.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	if task.Title != "ship the tools" || task.Status != tasks.TaskStatusDone {
		t.Errorf("GET returns %+v, want the task added and done", task)
	}

	transport.Drain()
	if feed := svc.Activity.For(string(id)); len(feed) != 2 {
		t.Errorf("activity feed = %+v, want the creation and the move", feed)
	}
}
