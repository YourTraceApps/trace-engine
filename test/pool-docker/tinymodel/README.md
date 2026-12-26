# tinymodel

The real model `combine2.sh` runs on several Docker computers together.

| | |
|---|---|
| Model | SmolLM2-360M-Instruct, Q8_0 GGUF (Apache-2.0) |
| Source | `HuggingFaceTB/SmolLM2-360M-Instruct-GGUF`, file `smollm2-360m-instruct-q8_0.gguf`, revision `593b5a2e04c8f3e4ee880263f93e0bd2901ad47f` |
| URL | https://huggingface.co/HuggingFaceTB/SmolLM2-360M-Instruct-GGUF/resolve/593b5a2e04c8f3e4ee880263f93e0bd2901ad47f/smollm2-360m-instruct-q8_0.gguf |
| Size | 386,404,992 bytes (0.39 GB; the pool works out it needs 0.39 x 1.2 + 1 = 1.46 GB) |
| SHA-256 | `48ab3034d0dd401fbc721eb1df3217902fee7dab9078992d66431f09b7750201` (Hugging Face's LFS digest; the download was hashed locally and matched) |

The file is not committed. `combine2.sh` uses the file `TINY_GGUF` points at, or
downloads it once into `TINY_DIR` (default `build/tinymodel/`, ignored by git),
and stops unless its SHA-256 is the one above.

`manifest.json` is an Ollama manifest whose model layer is that file, by its
digest. `Dockerfile.linux` puts it at
`/models/manifests/registry.ollama.ai/library/tinymodel/latest` (`OLLAMA_MODELS=/models`),
and `compose-combine.yml` mounts the file read-only as
`/models/blobs/sha256-48ab...0201`, which is where Ollama would keep it. So
`fakeollama` lists `tinymodel:latest` with the file's real size, and the
gateway's `OllamaBlob` finds the same file for llama-server, as it would find
a model Ollama downloaded.
