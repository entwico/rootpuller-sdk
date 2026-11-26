package rigger_test

import (
	"bytes"
	"errors"
	"testing"

	"connectrpc.com/connect"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	"github.com/entwico/rootpuller-sdk/rigger"
	"github.com/entwico/rootpuller-sdk/rootpullertest"
)

var errSkinned = errors.New("the model is already skinned")

func newService(t *testing.T, baseURL string) *rigger.Service {
	t.Helper()

	sdk, err := rootpullersdk.New(baseURL)
	if err != nil {
		t.Fatal(err)
	}

	return rigger.NewService(sdk)
}

func TestRigModelUploadsInChunksAndReturnsTheRig(t *testing.T) {
	t.Parallel()

	// 5 MiB: three chunks up, three chunks back
	payload := bytes.Repeat([]byte{0x47}, 5<<20)

	var (
		got     rootpullersdk.File
		gotOpts rigger.Options
	)

	srv := rootpullertest.NewServer(t, &rootpullertest.Rigger{
		RigFunc: func(model rootpullersdk.File, opts rigger.Options) (*rigger.Rig, error) {
			got, gotOpts = model, opts

			return &rigger.Rig{
				Seed:          9,
				Joints:        []rigger.Joint{{Name: "bone_0", Parent: -1}, {Name: "bone_1", Parent: 0}, {Name: "bone_2", Parent: 1}},
				VertexCount:   8304,
				TriangleCount: 9998,
				MaxInfluences: 4,
				Model:         rootpullersdk.File{Name: "rigged.glb", MIMEType: "model/gltf-binary", Data: payload},
			}, nil
		},
		Progress: []rigger.Progress{
			{Stage: rigger.StageLoading},
			{Stage: rigger.StageGenerating, Completed: 300},
			{Stage: rigger.StageExporting},
		},
	})

	var stages []rigger.Stage

	seed := int64(9)
	preserve := false
	beams := 3

	rig, err := newService(t, srv.URL).RigModel(t.Context(),
		rootpullersdk.UploadBytes("fox.glb", "model/gltf-binary", payload),
		&rigger.Options{
			PreserveOriginal: &preserve,
			Seed:             &seed,
			Sampling:         &rigger.Sampling{NumBeams: &beams},
			OnProgress:       func(p rigger.Progress) { stages = append(stages, p.Stage) },
		})
	if err != nil {
		t.Fatal(err)
	}

	if got.Name != "fox.glb" || !bytes.Equal(got.Data, payload) {
		t.Fatalf("server got %q with %d bytes", got.Name, len(got.Data))
	}

	if *gotOpts.PreserveOriginal || *gotOpts.Seed != 9 || *gotOpts.Sampling.NumBeams != 3 {
		t.Fatalf("options did not arrive: %+v", gotOpts)
	}

	if len(rig.Joints) != 3 || rig.Joints[2].Parent != 1 || rig.Seed != 9 || rig.TriangleCount != 9998 {
		t.Fatalf("unexpected rig: %+v", rig)
	}

	if rig.Model.Name != "rigged.glb" || rig.Model.MIMEType != "model/gltf-binary" || !bytes.Equal(rig.Model.Data, payload) {
		t.Fatalf("unexpected model: %q %q %d bytes", rig.Model.Name, rig.Model.MIMEType, len(rig.Model.Data))
	}

	want := []rigger.Stage{rigger.StageLoading, rigger.StageGenerating, rigger.StageExporting}
	if len(stages) != len(want) {
		t.Fatalf("stages = %v, want %v", stages, want)
	}
}

func TestRigModelDefaultsAreLeftToTheServer(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Rigger{})

	rig, err := newService(t, srv.URL).RigModel(t.Context(),
		rootpullersdk.UploadBytes("fox.glb", "model/gltf-binary", []byte("glTF")), nil)
	if err != nil {
		t.Fatal(err)
	}

	if !rig.PreserveOriginal {
		t.Fatal("an unset PreserveOriginal must reach the server unset, which preserves")
	}

	if rig.Seed == 0 || len(rig.Joints) != 2 || !bytes.Equal(rig.Model.Data, []byte("glTF")) {
		t.Fatalf("unexpected canned rig: %+v", rig)
	}
}

func TestRigModelKeepsTheServersCode(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Rigger{
		RigFunc: func(rootpullersdk.File, rigger.Options) (*rigger.Rig, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errSkinned)
		},
	})

	_, err := newService(t, srv.URL).RigModel(t.Context(),
		rootpullersdk.UploadBytes("fox.glb", "model/gltf-binary", []byte("glTF")), nil)

	var apiErr *rootpullersdk.Error
	if !errors.As(err, &apiErr) || apiErr.Code != connect.CodeInvalidArgument {
		t.Fatalf("err = %v, want invalid_argument", err)
	}
}

func TestRigModelRefusesAnythingButGLB(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Rigger{})

	_, err := newService(t, srv.URL).RigModel(t.Context(),
		rootpullersdk.UploadBytes("fox.fbx", "application/octet-stream", []byte("FBX")), nil)

	var apiErr *rootpullersdk.Error
	if !errors.As(err, &apiErr) || apiErr.Code != connect.CodeInvalidArgument {
		t.Fatalf("err = %v, want invalid_argument", err)
	}
}

func TestGetCapabilities(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Rigger{})

	caps, err := newService(t, srv.URL).GetCapabilities(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if caps.Model != "VAST-AI/SkinTokens" || caps.MaxBeams != 10 || caps.SamplingDefaults.NumBeams != 10 ||
		len(caps.Formats) != 1 || caps.Formats[0] != ".glb" || !caps.Postprocess {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
}
