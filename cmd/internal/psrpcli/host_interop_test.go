package psrpcli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smnsjas/go-psrpcore/host"
	"github.com/smnsjas/go-psrpcore/objects"
	"github.com/smnsjas/go-psrpcore/serialization"
)

type fixtureHost struct {
	*host.NullHost
	ui *fixtureUI
}

func (h fixtureHost) UI() host.HostUI { return h.ui }

type fixtureUI struct {
	host.NullHostUI
	fail bool
}

func (ui *fixtureUI) ReadLine() (string, error) {
	if ui.fail {
		return "", errors.New("synthetic UI error")
	}
	return "local input", nil
}
func (*fixtureUI) ReadLineAsSecureString() (*objects.SecureString, error) {
	return objects.NewSecureString("fixture ✓")
}

func (*fixtureUI) PromptForCredential(_, _, _, _ string, _ host.CredentialTypes, _ host.CredentialUIOptions) (*objects.PSCredential, error) {
	s, err := objects.NewSecureString("sample value")
	if err != nil {
		return nil, err
	}
	return objects.NewPSCredential("example", s), nil
}

const (
	fixtureLabel = "Label"
	fixtureHelp  = "Help"
)

func (*fixtureUI) Prompt(_, _ string, fields []host.FieldDescription) (map[string]any, error) {
	if len(fields) != 1 || fields[0].Name != "Value" || fields[0].Label != fixtureLabel || fields[0].HelpMessage != fixtureHelp || !fields[0].IsMandatory || fields[0].ParameterTypeFullName != "System.String" {
		return nil, errors.New("missing prompt metadata")
	}
	return map[string]any{fields[0].Name: "observed"}, nil
}

func (*fixtureUI) PromptForChoice(_, _ string, choices []host.ChoiceDescription, def int) (int, error) {
	if len(choices) != 1 || choices[0].Label != fixtureLabel || choices[0].HelpMessage != fixtureHelp || def != 0 {
		return 0, errors.New("missing choice metadata")
	}
	return 0, nil
}

func (*fixtureUI) Console() objects.Console {
	return objects.Console{
		ForegroundColor: 7, BackgroundColor: 1, CursorSize: 25,
		CursorPosition: objects.Coordinates{X: 3, Y: 4}, WindowPosition: objects.Coordinates{X: 1, Y: 2},
		BufferSize: objects.Size{Width: 140, Height: 500}, WindowSize: objects.Size{Width: 120, Height: 35},
		MaxWindowSize: objects.Size{Width: 130, Height: 45}, MaxPhysicalWindowSize: objects.Size{Width: 175, Height: 50},
		WindowTitle: "PSRP fixture",
	}
}

func (*fixtureUI) KeyAvailable() (bool, error) { return true, nil }
func (*fixtureUI) FlushInputBuffer() error     { return nil }
func (*fixtureUI) ReadKey(ctx context.Context, options int32) (host.KeyInfo, error) {
	if options != 6 {
		return host.KeyInfo{}, errors.New("unexpected read options")
	}
	return host.KeyInfo{VirtualKeyCode: 65, Character: 'a', KeyDown: true}, ctx.Err()
}

func (*fixtureUI) PromptForChoiceMultipleSelection(
	_, _ string, choices []host.ChoiceDescription, defaults []int32,
) ([]int32, error) {
	if len(choices) != 2 || len(defaults) != 2 || defaults[0] != 0 || defaults[1] != 1 {
		return nil, errors.New("missing choices or defaults")
	}
	return []int32{1, 0}, nil
}

func TestPowerShellHostInterop(t *testing.T) {
	path, err := PowerShellPath()
	if err != nil {
		t.Skipf("pwsh unavailable: %v", err)
	}
	for _, tt := range []struct {
		name, script string
		fail         bool
	}{
		{"prompt", `$d=[System.Management.Automation.Host.FieldDescription]::new('Value'); $d.Label='Label'; $d.HelpMessage='Help'; $Host.UI.Prompt('cap','msg',[System.Management.Automation.Host.FieldDescription[]]@($d)).Value -eq 'observed'`, false},
		{"choice", `$c=[System.Management.Automation.Host.ChoiceDescription]::new('Label','Help'); $Host.UI.PromptForChoice('cap','msg',[System.Management.Automation.Host.ChoiceDescription[]]@($c),0) -eq 0`, false},
		{"console", `$r = $Host.UI.RawUI
			[bool]($r.ForegroundColor -eq 7 -and $r.BackgroundColor -eq 1 -and
			$r.CursorPosition.X -eq 3 -and $r.WindowPosition.Y -eq 2 -and $r.CursorSize -eq 25 -and
			$r.BufferSize.Height -eq 500 -and $r.WindowSize.Width -eq 120 -and
			$r.MaxWindowSize.Height -eq 45 -and $r.MaxPhysicalWindowSize.Width -eq 175 -and
			$r.WindowTitle -eq 'PSRP fixture')`, false},
		{"keyboard", `$r = $Host.UI.RawUI
			$k = $r.ReadKey('NoEcho,IncludeKeyDown')
			$k.KeyDown -and $k.VirtualKeyCode -eq 65 -and $k.Character -ceq 'a' -and $k.ControlKeyState -eq 0`, false},
		{"multiple", `$choices = [System.Management.Automation.Host.ChoiceDescription[]]@('A','B')
			$selected = $Host.UI.PromptForChoice('cap','msg',$choices,[int[]]@(0,1))
			($selected -join ',') -eq '1,0'`, false},
		{"read", `$Host.UI.ReadLine() -eq 'local input'`, false},
		{"exception", `try { $null = $Host.UI.ReadLine(); $false } catch { $true }`, true},
		{"credential", `$c = $Host.UI.PromptForCredential('fixture','test','',''); $c.UserName -eq 'example' -and $c.Password.Length -eq 12`, false},
		{"secure", `$s = $Host.UI.ReadLineAsSecureString(); $s.Length -eq 9 -and [System.Net.NetworkCredential]::new('', $s).Password -eq 'fixture ✓'`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			h := fixtureHost{host.NewNullHost(), &fixtureUI{fail: tt.fail}}
			session, err := openWithHost(ctx, path, 1, nil, h)
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession(t, session)
			pl, err := session.Pool.CreatePipelineBuilder()
			if err != nil {
				t.Fatal(err)
			}
			pl.AddCommand(tt.script, true).SetNoInput(true)
			result, err := RunPipeline(ctx, pl)
			if err != nil || result.Err != nil || len(result.Output) != 1 || len(result.Errors) != 0 {
				t.Fatalf("prompt failed: %v, %v (outputs %d, errors %d)", err, result.Err, len(result.Output), len(result.Errors))
			}
			d := serialization.NewDeserializer()
			defer d.Close()
			values, err := d.Deserialize(result.Output[0])
			if err != nil || len(values) != 1 || values[0] != true {
				t.Fatalf("peer did not confirm host result (%v)", err)
			}
		})
	}
}

func closeSession(t *testing.T, session *Session) {
	t.Helper()
	if err := session.Close(); err != nil {
		t.Error(err)
	}
}

func TestPowerShellSessionKey(t *testing.T) {
	path, err := PowerShellPath()
	if err != nil {
		t.Skipf("pwsh unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	session, err := Open(ctx, path, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession(t, session)
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- session.Pool.ExchangeSessionKey(ctx) }()
	}
	for range cap(results) {
		if exchangeErr := <-results; exchangeErr != nil {
			t.Fatal(exchangeErr)
		}
	}
	const sample = "round trip 🔐"
	secret, err := objects.NewSecureString(sample)
	if err != nil {
		t.Fatal(err)
	}
	defer secret.Clear()
	pl, err := session.Pool.CreatePipelineBuilder()
	if err != nil {
		t.Fatal(err)
	}
	pl.AddCommand("Write-Output", false).AddParameter("InputObject", secret).SetNoInput(true)
	result, err := RunPipeline(ctx, pl)
	if err != nil || result.Err != nil || len(result.Output) != 1 || len(result.Errors) != 0 {
		t.Fatalf("secure pipeline failed: %v, %v (outputs %d, errors %d)", err, result.Err, len(result.Output), len(result.Errors))
	}
	checkSecureOutput(t, session.Pool.EncryptionProvider(), result.Output[0], sample)
}

func checkSecureOutput(t *testing.T, provider serialization.EncryptionProvider, data []byte, expected string) {
	t.Helper()
	d := serialization.NewDeserializerWithEncryption(provider)
	defer d.Close()
	values, err := d.Deserialize(data)
	if err != nil || len(values) != 1 {
		t.Fatalf("decode peer response: %v", err)
	}
	v := values[0]
	if wrapped, ok := v.(*serialization.PSObject); ok {
		v = wrapped.Value
	}
	ss, ok := v.(*objects.SecureString)
	if !ok {
		t.Fatalf("unexpected response type %T", v)
	}
	defer ss.Clear()
	plain, err := ss.Decrypt()
	defer clear(plain)
	if err != nil || string(plain) != expected {
		t.Error("secure value changed in transit")
	}
}
