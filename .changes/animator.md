---
bump: minor
---

`animator` package for `AnimatorService`: `AnimateModel` takes a rigged GLB and motion descriptions and returns the model with one animation clip per motion and take (`Animation`: clips with their seeds, the joints with the labels used and their rest positions, the facing pair, notes, and the file), with progress through `Options.OnProgress`; `GetCapabilities` reports limits and the guidance range. `rootpullertest.Animator` is its strict fake
