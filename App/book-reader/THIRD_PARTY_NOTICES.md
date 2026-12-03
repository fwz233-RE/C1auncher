# Third-party notices

The embedded GNU Unifont 16.0.04 subset is copied pixel-for-pixel from the C1ancher package manager. Its SIL OFL 1.1 license and copyright notices are in font-LICENSE.txt (source: assets/font-LICENSE.txt). No user books are distributed.

Complete corresponding source for Book Reader (`App/book-reader`), `App/c1device`, bitmap font inputs and generation/build scripts is published publicly at https://github.com/fwz233-RE/C1auncher. Starting with 0.1.24, the device package omits the embedded offline source tarball to reduce download and device storage size while retaining full `LICENSE`, `font-LICENSE.txt`, and third-party license files in `licenses/`. External Go dependencies are golang.org/x/image v0.45.0, golang.org/x/text v0.41.0 and golang.org/x/sys v0.47.0; see BUILDING.md for rebuilding with Go 1.26.4 (official toolchain source: https://go.dev/dl/go1.26.4.src.tar.gz). The Go toolchain itself is not bundled. First-party code is GPL-3.0-only, with its complete license in LICENSE; fonts and dependencies retain their separate terms.

Go runtime and golang.org/x/image, golang.org/x/text, golang.org/x/sys:

Copyright 2009 The Go Authors.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google LLC nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
