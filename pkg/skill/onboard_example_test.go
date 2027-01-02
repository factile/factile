package skill

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

func TestOnboardingSoftwareExample(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path, _, err := InstallOnboarding()
	if err != nil {
		t.Fatal(err)
	}
	const reference = "references/software-example.md"
	if !strings.Contains(readSkillTestFile(t, path), "("+reference+")") {
		t.Fatal("installed onboarding skill does not link to the software example")
	}
	example := readSkillTestFile(t, filepath.Join(filepath.Dir(path), reference))
	inputs, answers, ok := strings.Cut(example, "## Worked preview")
	if !ok {
		t.Fatal("missing worked preview")
	}
	public, restricted, ok := strings.Cut(answers, "### With engineering evidence")
	if !ok {
		t.Fatal("missing engineering preview")
	}

	// The public-only answer and proposed introductions cannot depend on private inputs.
	common, private, ok := strings.Cut(inputs, "## Additional engineering inputs")
	shared := regexp.MustCompile(`(?m)^> .+$`).FindAllString(restricted, -1)
	if !ok || len(shared) == 0 {
		t.Fatal("missing engineering inputs or shared introduction")
	}
	exposed := public + "\n" + strings.Join(shared, "\n")
	for _, fact := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(private, -1) {
		if !strings.Contains(common, fact[0]) && strings.Contains(exposed, fact[1]) {
			t.Errorf("shared text discloses restricted input %q", fact[1])
		}
	}

	// Read the two example guides as local fixtures and verify the cited revisions.
	workspace := newSkillTestWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	for _, guide := range []struct {
		path, source, link, revision, answer string
		engineering                          bool
	}{
		{"/library/help/print", "factile://post/help", "h1", "rev6", public, false},
		{"/labels", "factile://demo/checks", "b2", "rev5", restricted, true},
	} {
		_, block, found := strings.Cut(inputs, "```markdown\n")
		body, rest, closed := strings.Cut(block, "```")
		if !found || !closed {
			t.Fatalf("missing example input for %s", guide.path)
		}
		inputs = rest
		writeSkillTestFile(t, filepath.Join(workspace, "docs", guide.path+".md"), body)
		read, err := ws.Read(t.Context(), guide.path, factile.ReadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		revision := strings.TrimPrefix(read.Concept.Revision, "sha256:")[:12]
		var citation string
		for paragraph := range strings.SplitSeq(guide.answer, "\n\n") {
			if strings.Contains(paragraph, "`"+guide.path+"@"+revision+"`") {
				citation = paragraph
				break
			}
		}
		if citation == "" {
			t.Fatalf("missing citation to %s@%s", guide.path, revision)
		}
		for _, field := range []string{guide.source, guide.link, "stable", guide.revision} {
			if !strings.Contains(citation, "`"+field+"`") {
				t.Errorf("missing citation field %q for %s", field, guide.path)
			}
		}
		if guide.engineering && strings.Contains(exposed, revision) {
			t.Error("shared text discloses the private concept revision")
		}
		if strings.Contains(read.Concept.Markdown, "make labels") != guide.engineering ||
			strings.Contains(guide.answer, "make labels") != guide.engineering {
			t.Errorf("only the engineering evidence supports the check command in %s", guide.path)
		}
		bodyText := strings.Join(strings.Fields(read.Concept.Markdown), " ")
		if strings.Contains(strings.Join(strings.Fields(answers), " "), bodyText) {
			t.Errorf("preview copies the body of %s", guide.path)
		}
	}

	_, block, ok := strings.Cut(restricted, "```json\n")
	input, _, closed := strings.Cut(block, "```")
	var request remotesource.ProjectSetupRequest
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if !ok || !closed || !json.Valid([]byte(input)) || decoder.Decode(&request) != nil ||
		request.ProjectID != "p7" || request.Create != nil || len(request.Add) != 1 {
		t.Fatal("expected a selection-only preview for project p7")
	}
	add := request.Add[0]
	if add.BaseID != "k8" || add.Relation != "uses" || add.Policy != "follow" || add.Required == nil || *add.Required {
		t.Fatal("expected optional use of the existing Library entry k8 with follow policy")
	}
}
