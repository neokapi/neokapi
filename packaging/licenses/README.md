# License texts of the software linked into our binaries

`scripts/cli-licenses.sh` writes `THIRD_PARTY_LICENSES.txt`, the file each
download of `kapi` and of the `kapi-bowrain` plugin carries. It takes the
license of a Go library from the library itself, and of Go from the toolchain.
This directory holds the texts neither of them has.

**Do not edit these files, and do not type one from memory.** Each is a copy of
the project's own file:

| File | Linked into | Source |
| --- | --- | --- |
| `ICU.txt` | every binary | `LICENSE` of [unicode-org/icu](https://github.com/unicode-org/icu) at `release-79.1`, the version `scripts/build-icu-static.sh` builds |
| `MinGW-w64-runtime.txt` | Windows binaries | `COPYING.MinGW-w64-runtime/COPYING.MinGW-w64-runtime.txt` of [mingw-w64](https://github.com/mingw-w64/mingw-w64) at `977dd2f35754` |
| `winpthreads.txt` | Windows binaries | `mingw-w64-libraries/winpthreads/COPYING` of the same commit |
| `modules/github.com/mattn/go-localereader/LICENSE` | Windows binaries | `LICENSE` of [mattn/go-localereader](https://github.com/mattn/go-localereader) at `6bae6c923850`. The project added it after v0.0.1, whose README names the MIT license |

`modules/` holds the license of a Go library that ships none, under the
library's module path. The generator reads it only for such a library, and fails
when it finds no text at all.

The Windows binaries also contain the C++ runtime of their compiler: libstdc++
and libgcc on amd64, libc++ and compiler-rt on arm64. The GCC Runtime Library
Exception and the LLVM Exception let a compiled program leave out those notices.
