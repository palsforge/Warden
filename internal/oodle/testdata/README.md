Synthetic test streams from lztans (https://github.com/patodois/lztans, tests/vectors,
MIT OR Apache-2.0; the MIT licence is in ../LICENSE-lztans). Each was built from random bytes by
an encoder written from the format's grammar: no game data. `vectors.json` gives each one's
decompressed size and the SHA-256 of the expected output, or says it must be rejected.
The Leviathan vectors (not decoded here) and the large prefix/memset ones are left out.
