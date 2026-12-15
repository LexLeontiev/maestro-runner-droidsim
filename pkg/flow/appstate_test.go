package flow

import (
	"strings"
	"testing"
)

func TestParseAppStateSteps(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       AppStateStep
		save       bool
		err        string
	}{
		{
			name: "short save",
			yaml: "- saveAppState: logged_in\n",
			want: AppStateStep{BaseStep: BaseStep{StepType: StepSaveAppState}, Name: "logged_in"},
			save: true,
		},
		{
			name: "long restore",
			yaml: "- restoreAppState:\n    name: logged_in\n    appId: com.x\n    label: Restore\n    optional: true\n",
			want: AppStateStep{BaseStep: BaseStep{StepType: StepRestoreAppState, StepLabel: "Restore", Optional: true}, Name: "logged_in", AppID: "com.x"},
		},
		{name: "no name", yaml: "- saveAppState:\n    appId: com.x\n", err: "saveAppState needs a name"},
		{name: "empty", yaml: "- restoreAppState:\n", err: "restoreAppState needs a name"},
		{name: "list", yaml: "- saveAppState: [a]\n", err: "needs a name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Parse([]byte("appId: com.x\n---\n"+tc.yaml), "flow.yaml")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			s, ok := f.Steps[0].(*AppStateStep)
			if !ok {
				t.Fatalf("step = %T", f.Steps[0])
			}
			if *s != tc.want || s.Save() != tc.save {
				t.Fatalf("step = %+v, want %+v", *s, tc.want)
			}
			if got := s.Describe(); got != string(tc.want.StepType)+": logged_in" {
				t.Fatalf("Describe = %q", got)
			}
		})
	}
}
