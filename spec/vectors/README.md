# spec/vectors/

Conformance vectors (input and expected output) that the Go and the C code base both run (roadmap 6B.8 point 2).
A bug fix adds a vector that fails without the fix. Filled by F-07 and by every package that changes behaviour.
Empty in F-00.

## config/: generated vectors

Some vectors of `config/` derive from `spec/config/keys.json` or from Python (C-01):
`load/bad-values-every-key`, `bootcopy/masks-every-secret`, the `pyread/` goldens (Python's strict
configparser of F-05's Debian 13 root) and `arch/digest.json` (one SHA-256 over the load/ results
and save/ outputs, the same on amd64, arm64 and armv7). After a change of `keys.json` (a package
adding keys) run `tools/configvectors/regen.sh`; `TestArchDigest` and `TestLoadVectors` name it
when they fail for that reason. The generators are `tools/configvectors/genstore.py` (store
vectors), `genboot.py` (bootcopy mask and edited vectors) and `genpymask.py` (Python's
`mask_secrets`, from the Python repository at `ad3758c`).
