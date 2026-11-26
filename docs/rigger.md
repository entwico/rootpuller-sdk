# rigger

`RiggerService` gives a static 3D model a skeleton and skin weights, backed by
SkinTokens on a GPU worker that sleeps when idle.

```go
svc := rigger.NewService(sdk)

model, _ := os.Open("fox.glb")
defer model.Close()

rig, err := svc.RigModel(ctx, rootpullersdk.Upload{Name: "fox.glb", MIMEType: "model/gltf-binary", Content: model},
	&rigger.Options{OnProgress: func(p rigger.Progress) { log.Println(p.Stage, p.Completed) }})
if err != nil {
	return err
}

os.WriteFile("fox_rigged.glb", rig.Model.Data, 0o644)
for i, j := range rig.Joints {
	log.Println(i, j.Name, "parent", j.Parent)
}
```

**Input.** One binary glTF (`.glb`) with at least one triangle mesh and no skin.
`Capabilities` reports the upload cap and the vertex and triangle limits.
Already-skinned models, other formats and models over the limits are refused
with `INVALID_ARGUMENT` before any GPU time is spent.

**Output.** `Rig.Model` is the rigged model (`rigged.glb`). With the default
`PreserveOriginal` the skeleton and weights are transferred onto the uploaded
model, keeping its materials and scale; `false` returns the normalized,
untextured mesh the model works on. `Rig.Joints` lists the skeleton in
hierarchy order (`Parent` is an index into the list, `-1` for the root); joints
are named `bone_0` … `bone_N`, and naming them after body parts is left to the
caller. The skeleton follows the model as it is posed and oriented.

**Time.** A rig takes seconds to a minute on the GPU. A sleeping deployment
needs a few minutes to wake, and the worker shares its GPU with others, so
leave room for both in `ctx`'s deadline and watch `OnProgress`: `queued` and
`loading` while waiting, then `generating` (Completed counts tokens),
`decoding`, `postprocessing` (only when asked) and `exporting`.

**Reproducing.** `Rig.Seed` is reported; sending it back in `Options.Seed`
usually reproduces the rig on the same weights and GPU type. `Sampling`
overrides temperature, top-p, top-k, repetition penalty and beams (more beams
cost time and memory, up to `Capabilities.MaxBeams`).

Errors: `INVALID_ARGUMENT` for refused input, `FAILED_PRECONDITION` for
`Postprocess` on a deployment without it, `RESOURCE_EXHAUSTED` when the queue is
full, `UNAVAILABLE` while the model loads or when rigger is not configured,
`INTERNAL` when the generation did not produce a complete rig (try another seed).
