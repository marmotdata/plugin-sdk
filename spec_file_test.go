package pluginsdk

import "testing"

func TestGenerateConfigSpecFile(t *testing.T) {
	type config struct {
		TokenFile string `json:"token_file" file:"true"`
		Host      string `json:"host"`
	}
	for _, f := range GenerateConfigSpec(config{}) {
		if want := f.Name == "token_file"; f.File != want {
			t.Errorf("field %q: file %v, want %v", f.Name, f.File, want)
		}
	}
}
