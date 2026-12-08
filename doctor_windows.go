package toolbed

import "context"

// platformChecks are the checks of the shim in bin.
func (b *Bed) platformChecks() []Check { return []Check{{"shim", b.checkShim}} }

// checkShim finds a missing shim program and an old shim in bin.
func (b *Bed) checkShim(_ context.Context) ([]Finding, error) {
	bin := NewBin(b.home.Bin(), b.self)
	if _, err := bin.shimSource(); err != nil {
		return []Finding{{Subject: ShimProgram, Level: LevelProblem, Text: err.Error(),
			Fix: "install " + b.name + " again: the release zip has " + ShimProgram}}, nil
	}
	ok, err := bin.shimCurrent()
	if err != nil {
		return nil, err
	}
	if !ok {
		f := Finding{Subject: `bin\.shim\shim.exe`, Level: LevelProblem, Text: "it is not the shim of this build", Fix: b.name + " doctor --fix"}
		return []Finding{f.WithFix(func(ctx context.Context) error { _, err := b.Reconcile(ctx); return err })}, nil
	}
	return []Finding{{Subject: ShimProgram, Level: LevelOK, Text: "the shim of this build"}}, nil
}
