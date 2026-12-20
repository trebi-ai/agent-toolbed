package toolbed

import (
	"context"
	"errors"
)

// Asker is the questions that the library asks. Confirm gives the answer
// of a yes or no question. Choose gives the Key of each chosen option;
// with q.Multi false it gives exactly one key. Secret gives a value that
// the library never logs or prints. OpenURL opens a browser page or shows
// the address; it returns when the page is open, not when the user is done.
// An implementation returns ErrNeedsAnswer when it cannot ask.
type Asker interface {
	Confirm(ctx context.Context, q Question) (bool, error)
	Choose(ctx context.Context, q Question, options []Option) ([]string, error)
	Secret(ctx context.Context, q Question) (string, error)
	OpenURL(ctx context.Context, url string) error
}

// QuestionKind names the kind of a question. It is a closed enum.
type QuestionKind string

// The kinds of question of the library.
const (
	// AskPickCopy asks which of two copies to lock.
	AskPickCopy QuestionKind = "pick_copy"
	// AskPurge asks before uninstall removes the home.
	AskPurge QuestionKind = "purge"
	// AskLargePack asks before a state pack above statepack.LargeBytes.
	AskLargePack QuestionKind = "large_pack"
	// AskImport asks which tools to import.
	AskImport QuestionKind = "import"
	// AskImportBase asks to add the base tools.
	AskImportBase QuestionKind = "import_base"
	// AskTrustRepo asks to trust the skills and the tool sources of a
	// repository.
	AskTrustRepo QuestionKind = "trust_repo"
	// AskAddSkills asks to add the skills part of a tool.
	AskAddSkills QuestionKind = "add_skills"
	// AskCopySkill asks to copy a skill into a set.
	AskCopySkill QuestionKind = "copy_skill"
	// AskOpenBrowser asks whether to open the browser to log in.
	AskOpenBrowser QuestionKind = "open_browser"
	// AskAppSecret asks for the client secret of an own app.
	AskAppSecret QuestionKind = "app_secret"
	// AskRunLogin asks whether to run the login command of a tool.
	AskRunLogin QuestionKind = "run_login"
	// AskEnvValue asks for the value of an env token.
	AskEnvValue QuestionKind = "env_value"
	// AskAddMCP asks to add the MCP server part of a tool.
	AskAddMCP QuestionKind = "add_mcp"
	// AskAddLogin asks to add the login and check parts of a tool.
	AskAddLogin QuestionKind = "add_login"
	// AskAllowSet asks before a set is added.
	AskAllowSet QuestionKind = "allow_set"
	// AskReplaceSet asks before a set replaces another folder of the same name.
	AskReplaceSet QuestionKind = "replace_set"
	// AskSkillConflict asks which content of a conflicting skill to keep.
	AskSkillConflict QuestionKind = "skill_conflict"
	// AskOneHarness asks what to do with a skill in one harness only.
	AskOneHarness QuestionKind = "one_harness"
	// AskApplyPlan asks before an import changes the skill folders.
	AskApplyPlan QuestionKind = "apply_plan"
)

// Question is one question for a person. Subject is the tool, skill, file,
// or repository root that the question is about. Text is one line for a
// person. Detail is extra lines (a plan, a diff, the groups that a picker
// does not list). Default is the answer of an empty line.
type Question struct {
	Kind    QuestionKind `json:"kind"`
	Subject string       `json:"subject,omitempty"`
	Text    string       `json:"text"`
	Detail  []string     `json:"detail,omitempty"`
	Default bool         `json:"default"`
	Multi   bool         `json:"multi,omitempty"`
}

// Option is one choice of a Question. Selected marks a default choice
// (what --yes takes).
type Option struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Detail   string `json:"detail,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// ErrNeedsAnswer means that a command must ask a question, but the Asker
// cannot ask. It gives exit code 2.
var ErrNeedsAnswer = errors.New("toolbed: needs an answer; run with --yes")

// confirm asks a yes or no question. A nil Asker gives ErrNeedsAnswer.
func (b *Bed) confirm(ctx context.Context, q Question) (bool, error) {
	if b.asker == nil {
		return false, ErrNeedsAnswer
	}
	return b.asker.Confirm(ctx, q)
}

// choose asks a question with a list of choices. A nil Asker gives
// ErrNeedsAnswer.
func (b *Bed) choose(ctx context.Context, q Question, opts []Option) ([]string, error) {
	if b.asker == nil {
		return nil, ErrNeedsAnswer
	}
	return b.asker.Choose(ctx, q, opts)
}

// secret asks for a secret value. A nil Asker gives ErrNeedsAnswer.
func (b *Bed) secret(ctx context.Context, q Question) (string, error) { //nolint:unused // a product asks secret questions through this method
	if b.asker == nil {
		return "", ErrNeedsAnswer
	}
	return b.asker.Secret(ctx, q)
}
