package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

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
	return ts.URL
}

// connect returns a session of an AI client with the assistant of the server at url.
func connect(t *testing.T, url string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "taskflow-test", Version: "1"}, opts)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url + "/mcp/assistant"}, nil)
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

// standup returns the text the prompt puts to the model.
func standup(t *testing.T, session *mcp.ClientSession, args map[string]string) string {
	t.Helper()
	res, err := session.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "standup", Arguments: args})
	if err != nil {
		t.Fatalf("standup: %v", err)
	}
	return res.Messages[0].Content.(*mcp.TextContent).Text
}

// read returns the text of the resource at uri.
func read(t *testing.T, session *mcp.ClientSession, uri string) string {
	t.Helper()
	res, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatalf("read %s: %v", uri, err)
	}
	return res.Contents[0].Text
}

// get returns what the API answers a GET with.
func get[T any](t *testing.T, url string) T {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var answer T
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// addProject stores a project with n tasks, all todo.
func addProject(t *testing.T, svc *svccontext.ServiceContext, key shared.Slug, n int) (shared.ID, []tasks.Task) {
	t.Helper()
	p, err := svc.Store.CreateProject(&project.CreateProjectReq{Key: key, Name: "Team " + string(key)})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	added, err := svc.Store.BulkCreateTasks(&tasks.BulkCreateReq{ProjectID: p.ID, Tasks: make([]tasks.CreateTaskItem, n)})
	if err != nil {
		t.Fatalf("create tasks: %v", err)
	}
	return p.ID, added.Items
}

// The assistant and the HTTP API are routes of one server over the same logic:
// a task the tools add and finish is what the API returns, and it reaches the
// activity feed as it does from a POST and a PATCH.
func TestAssistantChangesWhatTheAPIReturns(t *testing.T) {
	svc, transport := bootEvents(t)
	url := bootServer(t, svc)
	session := connect(t, url, nil)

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

	task := get[tasks.Task](t, url+"/api/projects/v1/"+string(id)+"/tasks/"+string(added.ID))
	if task.Title != "ship the tools" || task.Status != tasks.TaskStatusDone {
		t.Errorf("GET returns %+v, want the task added and done", task)
	}

	transport.Drain()
	if feed := svc.Activity.For(string(id)); len(feed) != 2 {
		t.Errorf("activity feed = %+v, want the creation and the move", feed)
	}
}

// Nothing undoes archiving, so the user has the last word: without their yes the
// API returns the project as it was, and with it what they chose in the form. The
// open tasks are more than the page ListTasks returns by itself.
func TestArchiveProjectAsksTheUser(t *testing.T) {
	for _, tt := range []struct {
		name   string
		answer mcp.ElicitResult
		result string
		status project.ProjectStatus
		done   int
	}{
		{
			name:   "declined",
			answer: mcp.ElicitResult{Action: "decline"},
			result: "the user declined",
			status: project.ProjectStatusActive,
			done:   1,
		},
		{
			name:   "accepted as it is",
			answer: mcp.ElicitResult{Action: "accept"},
			result: `{"ok":true,"tasksDone":0}`,
			status: project.ProjectStatusArchived,
			done:   1,
		},
		{
			name:   "accepted with the tick",
			answer: mcp.ElicitResult{Action: "accept", Content: map[string]any{"markOpenTasksDone": true}},
			result: `{"ok":true,"tasksDone":24}`,
			status: project.ProjectStatusArchived,
			done:   25,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, _ := bootEvents(t)
			url := bootServer(t, svc)
			var question string
			session := connect(t, url, &mcp.ClientOptions{
				ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					question = req.Params.Message
					return &tt.answer, nil
				},
			})
			id, open := addProject(t, svc, "apollo", 25)
			for i, status := range []tasks.TaskStatus{tasks.TaskStatusDone, tasks.TaskStatusInProgress, tasks.TaskStatusBlocked} {
				callTool[tasks.Task](t, session, "move_task", map[string]any{"taskId": open[i].ID, "status": status})
			}
			other, _ := addProject(t, svc, "gemini", 1)

			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "archive_project", Arguments: map[string]any{"projectId": id}})
			if err != nil {
				t.Fatalf("archive_project: %v", err)
			}
			if question != "Archive the project Team apollo (apollo)? Open tasks: 24." {
				t.Errorf("the user was asked %q", question)
			}
			if text := res.Content[0].(*mcp.TextContent).Text; text != tt.result {
				t.Errorf("archive_project answers %s, want %s", text, tt.result)
			}
			projects := url + "/api/projects/v1/"
			if got := get[project.Project](t, projects+string(id)); got.Status != tt.status {
				t.Errorf("GET returns the project as %s, want %s", got.Status, tt.status)
			}
			if got := get[shared.Page[tasks.Task]](t, projects+string(id)+"/tasks?status=done"); got.Total != tt.done {
				t.Errorf("GET returns %d tasks of the project as done, want %d", got.Total, tt.done)
			}
			if got := get[shared.Page[tasks.Task]](t, projects+string(other)+"/tasks?status=done"); got.Total != 0 {
				t.Errorf("GET returns the task of another project as done")
			}
		})
	}
}

// This client cannot ask its user, so a question would fail the call.
func TestArchivingAgainAsksNobody(t *testing.T) {
	svc, _ := bootEvents(t)
	session := connect(t, bootServer(t, svc), nil)
	id, _ := addProject(t, svc, "apollo", 1)
	if err := svc.Store.ArchiveProject(id); err != nil {
		t.Fatal(err)
	}
	if res := callTool[shared.OkResp](t, session, "archive_project", map[string]any{"projectId": id}); !res.Ok {
		t.Errorf("archive_project = %+v, want ok", res)
	}
}

// craftgo checks the names of tools in a design's texts, but not those in the
// text a prompt's logic writes.
func TestStandupNamesToolsTheAIHas(t *testing.T) {
	svc, _ := bootEvents(t)
	session := connect(t, bootServer(t, svc), nil)
	text := standup(t, session, map[string]string{"project": "apol"})
	if !strings.Contains(text, `"apol"`) {
		t.Errorf("the text does not name the project:\n%s", text)
	}
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	known := map[string]bool{string(tasks.TaskStatusInProgress): true}
	for _, tool := range list.Tools {
		known[tool.Name] = true
	}
	for _, name := range regexp.MustCompile("[a-z]+(_[a-z]+)+").FindAllString(text, -1) {
		if !known[name] {
			t.Errorf("the text names %s, which is no tool of the block", name)
		}
	}
}

// The text names the first day to look at, a day back unless the user says more.
func TestStandupLooksBackTheDaysAskedFor(t *testing.T) {
	svc, _ := bootEvents(t)
	session := connect(t, bootServer(t, svc), nil)
	for _, tt := range []struct {
		args map[string]string
		back int
	}{
		{map[string]string{"project": "apol"}, 1},
		{map[string]string{"project": "apol", "days": "7"}, 7},
	} {
		day := func() string { return time.Now().UTC().AddDate(0, 0, -tt.back).Format(time.DateOnly) }
		before := day()
		text := standup(t, session, tt.args)
		// Midnight may pass while the prompt runs.
		if !strings.Contains(text, before) && !strings.Contains(text, day()) {
			t.Errorf("the text for %v does not name %s:\n%s", tt.args, before, text)
		}
	}
}

// A client that has the id of a project reads what the API returns for it, and
// an id the API does not find is no resource.
func TestProjectReadsAsTheAPIReturnsIt(t *testing.T) {
	svc, _ := bootEvents(t)
	url := bootServer(t, svc)
	session := connect(t, url, nil)
	id, _ := addProject(t, svc, "apollo", 1)

	var got project.Project
	if err := json.Unmarshal([]byte(read(t, session, "assistant://projects/"+string(id))), &got); err != nil {
		t.Fatal(err)
	}
	if want := get[project.Project](t, url+"/api/projects/v1/"+string(id)); !reflect.DeepEqual(got, want) {
		t.Errorf("the resource is %+v, and GET returns %+v", got, want)
	}

	_, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "assistant://projects/gone"})
	if err == nil || !strings.Contains(err.Error(), "Resource not found") {
		t.Errorf("a project that is not there reads as %v, want not found", err)
	}
}

// The guide is what a client lists by itself, and it has a line on every status.
func TestTaskGuideExplainsEveryStatus(t *testing.T) {
	svc, _ := bootEvents(t)
	session := connect(t, bootServer(t, svc), nil)
	list, err := session.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatalf("list resources: %v", err)
	}
	if len(list.Resources) != 1 {
		t.Fatalf("a client lists %d resources, want the guide alone", len(list.Resources))
	}
	guide := read(t, session, list.Resources[0].URI)
	for _, status := range []tasks.TaskStatus{tasks.TaskStatusTodo, tasks.TaskStatusInProgress, tasks.TaskStatusBlocked, tasks.TaskStatusDone} {
		if !strings.Contains(guide, "\n"+string(status)+": ") {
			t.Errorf("the guide does not explain %s:\n%s", status, guide)
		}
	}
}
