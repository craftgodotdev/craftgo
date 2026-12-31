package idents

import (
	"reflect"
	"testing"
)

func TestGoFieldNameTable(t *testing.T) {
	cases := map[string]string{
		"":            "",
		"id":          "ID",
		"firstName":   "FirstName",
		"name":        "Name",
		"Name":        "Name",
		"user_id":     "UserID",
		"userId":      "UserID",
		"USER_ID":     "UserID", // USER → User (title-case), ID stays as initialism
		"http":        "HTTP",
		"http_url":    "HTTPURL",
		"my_id":       "MyID",
		"DBError":     "DBError",
		"HTTPRequest": "HTTPRequest",
	}
	for in, want := range cases {
		got := GoFieldName(in)
		if got != want {
			t.Errorf("GoFieldName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDedupNoCollision(t *testing.T) {
	resolved, collisions := DedupGoFieldNames([]string{"name", "email", "age"})
	if !reflect.DeepEqual(resolved, []string{"Name", "Email", "Age"}) {
		t.Errorf("got %v", resolved)
	}
	if len(collisions) != 0 {
		t.Errorf("expected no collisions, got %v", collisions)
	}
}

// TestDedupUserIdVsUserID checks that `user_id` and `userId` collide on
// `UserID` and the second becomes `UserID_2`.
func TestDedupUserIdVsUserID(t *testing.T) {
	resolved, collisions := DedupGoFieldNames([]string{"user_id", "userId"})
	want := []string{"UserID", "UserID_2"}
	if !reflect.DeepEqual(resolved, want) {
		t.Errorf("resolved = %v, want %v", resolved, want)
	}
	if len(collisions) != 1 {
		t.Fatalf("expected 1 collision group, got %d", len(collisions))
	}
	c := collisions[0]
	if c.CanonicalGoName != "UserID" {
		t.Errorf("canonical = %q", c.CanonicalGoName)
	}
	if !reflect.DeepEqual(c.DSLNames, []string{"user_id", "userId"}) {
		t.Errorf("DSL names = %v", c.DSLNames)
	}
	if !reflect.DeepEqual(c.ResolvedGoNames, []string{"UserID", "UserID_2"}) {
		t.Errorf("resolved = %v", c.ResolvedGoNames)
	}
}

// TestDedupThreeWayCollision checks that three names mapping to `UserID` form
// one group, suffixed `_2` and `_3`.
func TestDedupThreeWayCollision(t *testing.T) {
	resolved, collisions := DedupGoFieldNames([]string{"user_id", "userId", "USER_ID"})
	want := []string{"UserID", "UserID_2", "UserID_3"}
	if !reflect.DeepEqual(resolved, want) {
		t.Errorf("resolved = %v, want %v", resolved, want)
	}
	if len(collisions) != 1 {
		t.Fatalf("expected 1 collision group of 3, got %d", len(collisions))
	}
	if len(collisions[0].DSLNames) != 3 {
		t.Errorf("collision should record all 3 DSL spellings, got %v", collisions[0].DSLNames)
	}
}

// TestDedupOrderStability checks that the first occurrence keeps the bare
// name whichever spelling it uses.
func TestDedupOrderStability(t *testing.T) {
	resolved, _ := DedupGoFieldNames([]string{"userId", "user_id"})
	if resolved[0] != "UserID" {
		t.Errorf("first occurrence must keep canonical name; got %q", resolved[0])
	}
	if resolved[1] != "UserID_2" {
		t.Errorf("second occurrence must take the suffix; got %q", resolved[1])
	}
}

func TestFileName(t *testing.T) {
	cases := []struct{ name, kebab, snake, camel string }{
		{"CreateUser", "create-user", "create_user", "createUser"},
		{"UserService", "user-service", "user_service", "userService"},
		{"ListV2Items", "list-v2items", "list_v2items", "listV2items"},
		{"ping", "ping", "ping", "ping"},
	}
	for _, c := range cases {
		if got := FileName(c.name, FileCaseKebab); got != c.kebab {
			t.Errorf("FileName(%q, kebab) = %q, want %q", c.name, got, c.kebab)
		}
		if got := FileName(c.name, FileCaseSnake); got != c.snake {
			t.Errorf("FileName(%q, snake) = %q, want %q", c.name, got, c.snake)
		}
		if got := FileName(c.name, FileCaseCamel); got != c.camel {
			t.Errorf("FileName(%q, camel) = %q, want %q", c.name, got, c.camel)
		}
		// An empty style is the default case.
		if got := FileName(c.name, ""); got != FileName(c.name, DefaultFileCase) {
			t.Errorf("FileName(%q, \"\") = %q, want %q", c.name, got, FileName(c.name, DefaultFileCase))
		}
		if got := KebabCase(c.name); got != c.kebab {
			t.Errorf("KebabCase(%q) = %q, want %q", c.name, got, c.kebab)
		}
		if got := ToolName(c.name); got != c.snake {
			t.Errorf("ToolName(%q) = %q, want %q", c.name, got, c.snake)
		}
	}
}

// A tool's name keeps a plural acronym one word, which its file's name does not.
// An `As` or `Is` that another word follows is the acronym's end or a word itself.
func TestToolNameKeepsPluralAcronyms(t *testing.T) {
	for name, want := range map[string]struct{ tool, file string }{
		"ListSKUs":         {"list_skus", "list_sk_us"},
		"ListIDs":          {"list_ids", "list_i_ds"},
		"ListAPIs":         {"list_apis", "list_ap_is"},
		"ListEULAs":        {"list_eulas", "list_eul_as"},
		"SKUs":             {"skus", "sk_us"},
		"ListIDsByOwner":   {"list_ids_by_owner", "list_i_ds_by_owner"},
		"ListURLs_old":     {"list_urls_old", "list_ur_ls_old"},
		"ListSKUsV2":       {"list_skus_v2", "list_sk_us_v2"},
		"ListVMs2":         {"list_vms2", "list_v_ms2"},
		"ExportIDsCSV":     {"export_ids_csv", "export_i_ds_csv"},
		"ListAPIsByOwner":  {"list_apis_by_owner", "list_ap_is_by_owner"},
		"ListSLAsByShop":   {"list_slas_by_shop", "list_sl_as_by_shop"},
		"ExportPDFAsImage": {"export_pdf_as_image", "export_pdf_as_image"},
		"CheckSKUIsActive": {"check_sku_is_active", "check_sku_is_active"},
		"UseIDAsKey":       {"use_id_as_key", "use_id_as_key"},
		"GetAPIUsage":      {"get_api_usage", "get_api_usage"},
		"GetAPIUse":        {"get_api_use", "get_api_use"},
		"ListUUIDsByOwner": {"list_uuids_by_owner", "list_uui_ds_by_owner"},
		"SendSMSToShop":    {"send_sms_to_shop", "send_sms_to_shop"},
		"GetUSStates":      {"get_us_states", "get_us_states"},
		"SaveAs":           {"save_as", "save_as"},
		"list_skus":        {"list_skus", "list_skus"},
	} {
		if got := ToolName(name); got != want.tool {
			t.Errorf("ToolName(%q) = %q, want %q", name, got, want.tool)
		}
		if got := FileName(name, FileCaseSnake); got != want.file {
			t.Errorf("FileName(%q, snake) = %q, want %q", name, got, want.file)
		}
	}
}

// A tool's title is its name in words, an acronym as it is written.
func TestToolTitle(t *testing.T) {
	for name, want := range map[string]string{
		"TrackParcel": "Track parcel",
		"ListSKUs":    "List SKUs",
		"HTTPPing":    "HTTP ping",
		"GetOrderURL": "Get order URL",
		"GetAVideoV2": "Get a video v2",
		"Search":      "Search",
	} {
		if got := ToolTitle(name); got != want {
			t.Errorf("ToolTitle(%q) = %q, want %q", name, got, want)
		}
	}
}

// A field and an enum value, which may start in lower case, have a title as a tool has.
func TestToolTitleOfAField(t *testing.T) {
	for name, want := range map[string]string{
		"note":           "Note",
		"giftWrap":       "Gift wrap",
		"address_line_2": "Address line 2",
		"orderIDs":       "Order IDs",
		"SKUs":           "SKUs",
		"CashOnDelivery": "Cash on delivery",
		"x":              "X",
	} {
		if got := ToolTitle(name); got != want {
			t.Errorf("ToolTitle(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSecurityFileName(t *testing.T) {
	for style, want := range map[string]string{
		"":            "partner_key_security",
		FileCaseKebab: "partner-key-security",
		FileCaseCamel: "partnerKeySecurity",
	} {
		if got := SecurityFileName("partnerKey", style); got != want {
			t.Errorf("SecurityFileName(partnerKey, %q) = %q, want %q", style, got, want)
		}
	}
}

func TestFileNameWordsSuffix(t *testing.T) {
	// An appended literal word takes the case's separator.
	words := append(SplitFieldName("AuthRequired"), "middleware")
	want := map[string]string{
		"kebab": "auth-required-middleware",
		"snake": "auth_required_middleware",
		"camel": "authRequiredMiddleware",
	}
	for style, exp := range want {
		if got := FileNameWords(style, words); got != exp {
			t.Errorf("FileNameWords(%q) = %q, want %q", style, got, exp)
		}
	}
}

func TestPascalCase(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"orders", "Orders"},
		{"user_profile", "UserProfile"},
		{"order-service", "OrderService"},
		{"admin/ops", "AdminOps"},
		{"admin/legacy/v2", "AdminLegacyV2"},
		{"admin//ops", "AdminOps"},
		{"/admin", "Admin"},
		{"trailing_", "Trailing"},
		{"_leading", "Leading"},
		{"_", ""},
		{"Already", "Already"},
		{"v2", "V2"},
		{"a1_b2", "A1B2"},
	}
	for _, c := range cases {
		if got := PascalCase(c.in); got != c.want {
			t.Errorf("PascalCase(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestErrorNames(t *testing.T) {
	cases := []struct{ dsl, typeName, bodyName, codeName, ctorName string }{
		{"UserGone", "UserGoneErr", "UserGoneBody", "ErrCodeUserGone", "NewUserGoneErr"},
		{"QuotaErr", "QuotaErr", "QuotaErrBody", "ErrCodeQuotaErr", "NewQuotaErr"},
		{"AuthError", "AuthError", "AuthErrorBody", "ErrCodeAuthError", "NewAuthError"},
	}
	for _, c := range cases {
		if got := ErrorTypeName(c.dsl); got != c.typeName {
			t.Errorf("ErrorTypeName(%q) = %q, want %q", c.dsl, got, c.typeName)
		}
		if got := ErrorBodyName(c.dsl); got != c.bodyName {
			t.Errorf("ErrorBodyName(%q) = %q, want %q", c.dsl, got, c.bodyName)
		}
		if got := ErrorCodeName(c.dsl); got != c.codeName {
			t.Errorf("ErrorCodeName(%q) = %q, want %q", c.dsl, got, c.codeName)
		}
		if got := ErrorConstructorName(c.dsl); got != c.ctorName {
			t.Errorf("ErrorConstructorName(%q) = %q, want %q", c.dsl, got, c.ctorName)
		}
	}
}

func TestEnumConstNames(t *testing.T) {
	got := EnumConstNames("Status", []string{"Active", "active", "on_hold"})
	want := []string{"StatusActive", "StatusActive_2", "StatusOnHold"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EnumConstNames = %v, want %v", got, want)
	}
}

func TestEditDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"mcp", "mcp", 0},
		{"mcp", "mcpp", 1},
		{"mmcp", "mcp", 1},
		{"mcp", "mcq", 1},
		{"kitten", "sitting", 3},
		{"", "mcp", 3},
	} {
		if d, back := EditDistance(c.a, c.b), EditDistance(c.b, c.a); d != c.want || back != c.want {
			t.Errorf("EditDistance(%q, %q) = %d and %d back, want %d", c.a, c.b, d, back, c.want)
		}
	}
}

func TestEventContractName(t *testing.T) {
	if got := EventContractName("OrderPlaced"); got != "OrderPlacedContract" {
		t.Errorf("EventContractName = %q, want OrderPlacedContract", got)
	}
}

// A file name the go command ignores, or builds only for tests or one
// system, is named; others are not.
func TestGoFileProblem(t *testing.T) {
	for _, base := range []string{"run_test", "create_ab_test", "list_windows", "move_arm", "get_linux_amd64", "list_windows_test", "_hidden", ".dot"} {
		if GoFileProblem(base) == "" {
			t.Errorf("%s: want a problem", base)
		}
	}
	for _, base := range []string{"windows", "test", "get_unix", "run-test", "runTest", "list_items", "get_testing", "attest"} {
		if why := GoFileProblem(base); why != "" {
			t.Errorf("%s: unexpected problem %q", base, why)
		}
	}
}
