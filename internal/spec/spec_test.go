package spec

import "testing"

// Every public operation must map to exactly one command. A collision would
// make an endpoint unreachable, so Parse fails loudly instead.
func TestEmbeddedSchemaMapsEveryOperationToUniqueCommand(t *testing.T) {
	doc, err := Parse(embedded, "embedded")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Operations) < 150 {
		t.Fatalf("expected the full public surface, got %d operations", len(doc.Operations))
	}
	for _, want := range [][2]string{
		{"messages send", "POST /api/v1/messages/send"},
		{"devices get", "GET /api/v1/devices/{device_id}"},
		{"contacts list-groups", "GET /api/v1/contacts/groups"},
		{"quick-replies delete", "DELETE /api/v1/quick-replies/{quick_reply_id}"},
	} {
		op, ok := doc.Find(want[0])
		if !ok || op.Method+" "+op.Path != want[1] {
			t.Errorf("command %q: got %s %s, want %s", want[0], op.Method, op.Path, want[1])
		}
	}
	for _, op := range doc.Operations {
		for _, p := range op.Params {
			if p.Name == "Authorization" {
				t.Errorf("%s exposes the Authorization header as a flag", op.ID)
			}
		}
	}
}

func TestParseRejectsCollidingCommands(t *testing.T) {
	raw := []byte(`{"paths":{
		"/api/v1/things":{"get":{"operationId":"list_things","tags":["things"]}},
		"/api/v1/things/all":{"get":{"operationId":"list_things","tags":["things"]}}}}`)
	if _, err := Parse(raw, "test"); err == nil {
		t.Fatal("expected a collision error")
	}
}
