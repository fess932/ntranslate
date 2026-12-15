package translate

// Stage names what a translator is busy with.
type Stage string

const (
	StageDownload  Stage = "download"
	StageTerms     Stage = "terms"
	StageTranslate Stage = "translate"
	StageSummary   Stage = "summary"
	StageSave      Stage = "save"
)

// Step is one report of progress: the stage, and inside a translation which
// piece of the chapter and which attempt at it.
type Step struct {
	Stage      Stage
	Piece      int
	Pieces     int
	Attempt    int
	Paragraphs int
	Candidates int
}

// Report passes a step to Progress, when it is set.
func (t *Translator) Report(s Step) {
	if t.Progress != nil {
		t.Progress(s)
	}
}
