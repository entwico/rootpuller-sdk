# animator

`AnimatorService` animates a rigged 3D model from text, backed by UniMate on a
GPU worker that sleeps when idle. One call takes a rigged model and a list of
motion descriptions and returns the model with one animation clip per
description and take.

```go
svc := animator.NewService(sdk)

model, _ := os.Open("fox_rigged.glb")
defer model.Close()

takes := 3
animation, err := svc.AnimateModel(ctx, rootpullersdk.Upload{Name: "fox_rigged.glb", MIMEType: "model/gltf-binary", Content: model},
	&animator.Options{
		Motions: []animator.Motion{
			{Prompt: "An object walks forward.", Name: "walk"},
			{Prompt: "An object sneaks forward slowly with its body low.", Name: "sneak"},
		},
		Takes:  &takes,
		Labels: map[string]string{"bone_0": "Hips", "bone_21": "Left Thigh", "bone_26": "Right Thigh"},
		Facing: &animator.Facing{Right: "bone_26", Left: "bone_21"},
		OnProgress: func(p animator.Progress) { log.Println(p.Stage, p.Completed, p.Total) },
	})
if err != nil {
	return err
}

os.WriteFile("fox_animated.glb", animation.Model.Data, 0o644)
for _, clip := range animation.Clips {
	log.Println(clip.Name, clip.Seed)
}
```

**Input.** One binary glTF (`.glb`) with a mesh skinned to a skeleton, such as
`rigger` returns. `Capabilities` reports the upload cap and the joint limits
(the released model takes up to 70 joints). Static models, other formats and
skeletons outside the limits are refused with `INVALID_ARGUMENT` before any GPU
time is spent.

**Motions and takes.** A prompt is plain English; the model was trained on
captions that start with "An object". Every motion yields `Takes` clips (default
1), named `<name>` or, with several takes, `<name>_1`, `<name>_2`, …; a motion
without a name is `clip_<index>`. Results vary a lot between takes, so ask for a
few and pick. Take *n* uses `Seed + n`, and each `Clip.Seed` reproduces that clip
with its prompt. `Guidance` is how strongly a clip follows its prompt (default 3).
Every clip is `Capabilities.ClipFrames` frames at `Capabilities.FPS`, and stays
in place apart from the root's path.

**Labels and facing.** The model reads the skeleton through anatomical joint
labels ("Hips", "Spine", "Left Thigh", "Tail") and a facing pair (two joints side
by side, right first). Joints that already carry such names are labelled by the
server. Joints named `bone_0` … `bone_N` are not: without `Labels` the motion
ignores the anatomy. `Animation.Joints` reports, per joint, the label used,
`Unlabelled`, and the rest position (Y up), and `Animation.Notes` says what is
missing, so a first call without labels shows what to label.

**Output.** `Animation.Model` is the animated model (`animated.glb`) holding one
animation per clip, with its texture. It is rebuilt in the motion model's own
frame: rest pose, orientation and scale differ from the upload, so use the clips
with the returned model, not with the uploaded one.

**Time.** Seconds per clip on the GPU. A sleeping deployment needs a few minutes
to wake, and the worker shares its GPU with others, so leave room for both in
`ctx`'s deadline and watch `OnProgress`: `queued` and `loading` while waiting,
then `preparing`, `generating` (Completed of Total clips) and `exporting`.

**License.** UniMate's released weights are CC BY-NC 4.0: non-commercial use.

Errors: `INVALID_ARGUMENT` for refused input, for options out of range, and for
labels or a facing pair that do not fit the skeleton; `RESOURCE_EXHAUSTED` when
the queue is full; `UNAVAILABLE` while the model loads or when animator is not
configured; `INTERNAL` when the generation or the export failed.
