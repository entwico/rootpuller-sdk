package animator_test

import (
	"bytes"
	"errors"
	"testing"

	"connectrpc.com/connect"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	"github.com/entwico/rootpuller-sdk/animator"
	"github.com/entwico/rootpuller-sdk/rootpullertest"
)

const (
	walkPrompt   = "An object walks forward."
	modelName    = "fox.glb"
	modelType    = "model/gltf-binary"
	animatedName = "animated.glb"
	rootJoint    = "bone_0"
	childJoint   = "bone_1"
	hipsLabel    = "Hips"
)

var errNoSkeleton = errors.New("the model has no skeleton")

func newService(t *testing.T, baseURL string) *animator.Service {
	t.Helper()

	sdk, err := rootpullersdk.New(baseURL)
	if err != nil {
		t.Fatal(err)
	}

	return animator.NewService(sdk)
}

func TestAnimateModelUploadsInChunksAndReturnsTheAnimation(t *testing.T) {
	t.Parallel()

	// 5 MiB: three chunks up, three chunks back
	payload := bytes.Repeat([]byte{0x47}, 5<<20)

	var (
		got     rootpullersdk.File
		gotOpts animator.Options
	)

	srv := rootpullertest.NewServer(t, &rootpullertest.Animator{
		AnimateFunc: func(model rootpullersdk.File, opts animator.Options) (*animator.Animation, error) {
			got, gotOpts = model, opts

			return &animator.Animation{
				Seed:     9,
				Guidance: 4.5,
				Clips:    []animator.Clip{{Name: "walk_1", Prompt: walkPrompt, Seed: 9, Frames: 60}, {Name: "walk_2", Prompt: walkPrompt, Seed: 10, Frames: 60}},
				FPS:      30,
				Joints: []animator.Joint{
					{Name: rootJoint, Parent: -1, Label: hipsLabel, Y: 0.5},
					{Name: childJoint, Parent: 0, Label: "Bone", Unlabelled: true, X: 0.25, Y: 0.75, Z: -1},
				},
				Facing: animator.Facing{Right: childJoint, Left: rootJoint},
				Notes:  []string{"1 of 2 joints have no anatomical label"},
				Model:  rootpullersdk.File{Name: animatedName, MIMEType: modelType, Data: payload},
			}, nil
		},
		Progress: []animator.Progress{
			{Stage: animator.StageLoading},
			{Stage: animator.StagePreparing},
			{Stage: animator.StageGenerating, Completed: 1, Total: 2},
			{Stage: animator.StageExporting},
		},
	})

	var progress []animator.Progress

	seed := int64(9)
	takes := 2
	guidance := 4.5

	animation, err := newService(t, srv.URL).AnimateModel(t.Context(),
		rootpullersdk.UploadBytes(modelName, modelType, payload),
		&animator.Options{
			Motions:    []animator.Motion{{Prompt: walkPrompt, Name: "walk"}},
			Takes:      &takes,
			Guidance:   &guidance,
			Seed:       &seed,
			Labels:     map[string]string{rootJoint: hipsLabel},
			Facing:     &animator.Facing{Right: childJoint, Left: rootJoint},
			OnProgress: func(p animator.Progress) { progress = append(progress, p) },
		})
	if err != nil {
		t.Fatal(err)
	}

	if got.Name != modelName || !bytes.Equal(got.Data, payload) {
		t.Fatalf("server got %q with %d bytes", got.Name, len(got.Data))
	}

	if len(gotOpts.Motions) != 1 || gotOpts.Motions[0] != (animator.Motion{Prompt: walkPrompt, Name: "walk"}) ||
		*gotOpts.Takes != 2 || *gotOpts.Guidance != 4.5 || *gotOpts.Seed != 9 ||
		gotOpts.Labels[rootJoint] != hipsLabel || *gotOpts.Facing != (animator.Facing{Right: childJoint, Left: rootJoint}) {
		t.Fatalf("options did not arrive: %+v", gotOpts)
	}

	if len(animation.Clips) != 2 || animation.Clips[1] != (animator.Clip{Name: "walk_2", Prompt: walkPrompt, Seed: 10, Frames: 60}) ||
		animation.FPS != 30 || animation.Guidance != 4.5 {
		t.Fatalf("unexpected clips: %+v", animation)
	}

	if len(animation.Joints) != 2 || !animation.Joints[1].Unlabelled || animation.Joints[1].Z != -1 ||
		animation.Joints[0].Parent != -1 || animation.Facing.Right != childJoint || len(animation.Notes) != 1 {
		t.Fatalf("unexpected skeleton: %+v", animation)
	}

	if animation.Model.Name != animatedName || animation.Model.MIMEType != modelType || !bytes.Equal(animation.Model.Data, payload) {
		t.Fatalf("unexpected model: %q %q %d bytes", animation.Model.Name, animation.Model.MIMEType, len(animation.Model.Data))
	}

	if len(progress) != 4 || progress[2] != (animator.Progress{Stage: animator.StageGenerating, Completed: 1, Total: 2}) {
		t.Fatalf("unexpected progress: %+v", progress)
	}
}

func TestAnimateModelDefaultsAreLeftToTheServer(t *testing.T) {
	t.Parallel()

	var gotOpts animator.Options

	fake := &rootpullertest.Animator{}
	fake.AnimateFunc = func(_ rootpullersdk.File, opts animator.Options) (*animator.Animation, error) {
		gotOpts = opts

		return &animator.Animation{Model: rootpullersdk.File{Name: animatedName, MIMEType: modelType, Data: []byte("glTF")}}, nil
	}
	srv := rootpullertest.NewServer(t, fake)

	_, err := newService(t, srv.URL).AnimateModel(t.Context(),
		rootpullersdk.UploadBytes(modelName, modelType, []byte("glTF")),
		&animator.Options{Motions: []animator.Motion{{Prompt: walkPrompt}}})
	if err != nil {
		t.Fatal(err)
	}

	if gotOpts.Takes != nil || gotOpts.Guidance != nil || gotOpts.Seed != nil || gotOpts.Facing != nil || len(gotOpts.Labels) != 0 {
		t.Fatalf("unset options must reach the server unset: %+v", gotOpts)
	}
}

func TestTheCannedAnimationNamesAndSeedsClipsLikeTheServer(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Animator{})
	takes := 2

	animation, err := newService(t, srv.URL).AnimateModel(t.Context(),
		rootpullersdk.UploadBytes(modelName, modelType, []byte("glTF")),
		&animator.Options{
			Motions: []animator.Motion{{Prompt: walkPrompt}, {Prompt: "An object runs.", Name: "run"}},
			Takes:   &takes,
			Labels:  map[string]string{childJoint: "Spine"},
		})
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(animation.Clips))
	for _, c := range animation.Clips {
		names = append(names, c.Name)
	}

	want := []string{"clip_0_1", "clip_0_2", "run_1", "run_2"}
	if len(names) != len(want) {
		t.Fatalf("clips = %v, want %v", names, want)
	}

	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("clips = %v, want %v", names, want)
		}
	}

	if animation.Clips[1].Seed != animation.Clips[0].Seed+1 || animation.Clips[2].Seed != animation.Clips[0].Seed {
		t.Fatalf("take n must use seed + n: %+v", animation.Clips)
	}

	if !animation.Joints[0].Unlabelled || animation.Joints[1].Unlabelled || animation.Joints[1].Label != "Spine" {
		t.Fatalf("labels did not reach the joints: %+v", animation.Joints)
	}

	if !bytes.Equal(animation.Model.Data, []byte("glTF")) {
		t.Fatalf("the canned model is the upload, got %d bytes", len(animation.Model.Data))
	}
}

func TestAnimateModelKeepsTheServersCode(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Animator{
		AnimateFunc: func(rootpullersdk.File, animator.Options) (*animator.Animation, error) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errNoSkeleton)
		},
	})

	_, err := newService(t, srv.URL).AnimateModel(t.Context(),
		rootpullersdk.UploadBytes(modelName, modelType, []byte("glTF")),
		&animator.Options{Motions: []animator.Motion{{Prompt: walkPrompt}}})

	var apiErr *rootpullersdk.Error
	if !errors.As(err, &apiErr) || apiErr.Code != connect.CodeInvalidArgument {
		t.Fatalf("err = %v, want invalid_argument", err)
	}
}

func TestAnimateModelRefusesWhatTheServerWould(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Animator{})
	walk := &animator.Options{Motions: []animator.Motion{{Prompt: walkPrompt}}}

	cases := map[string]struct {
		name string
		opts *animator.Options
	}{
		"not a glb":       {name: "fox.fbx", opts: walk},
		"no motions":      {name: modelName, opts: nil},
		"an empty prompt": {name: modelName, opts: &animator.Options{Motions: []animator.Motion{{Prompt: " "}}}},
	}

	for label, tc := range cases {
		_, err := newService(t, srv.URL).AnimateModel(t.Context(),
			rootpullersdk.UploadBytes(tc.name, modelType, []byte("glTF")), tc.opts)

		var apiErr *rootpullersdk.Error
		if !errors.As(err, &apiErr) || apiErr.Code != connect.CodeInvalidArgument {
			t.Fatalf("%s: err = %v, want invalid_argument", label, err)
		}
	}
}

func TestGetCapabilities(t *testing.T) {
	t.Parallel()

	srv := rootpullertest.NewServer(t, &rootpullertest.Animator{})

	caps, err := newService(t, srv.URL).GetCapabilities(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if caps.Model != "Linzhan/UniMate/unimate_uniml3d_f60_v3" || caps.MaxJoints != 70 || caps.MaxClips != 16 ||
		caps.DefaultGuidance != 3 || caps.ClipFrames != 60 || caps.FPS != 30 ||
		len(caps.Formats) != 1 || caps.Formats[0] != ".glb" {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
}
