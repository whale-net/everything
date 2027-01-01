# syntax=docker/dockerfile:1
# Toolchain and build stages for the project-built browser OpenSCAD engine.
# build.sh supplies every *_SHA256 build argument from versions.lock and stages
# the corresponding source tarballs under sources/ in the build context.

ARG TOOLCHAIN_IMAGE=openscad/wasm-base@sha256:f73d33d5f2fd4c7ae4d3aaacb1e2e2deb193b878b38bb80c8235c933ac340c66
FROM ${TOOLCHAIN_IMAGE} AS toolchain

# Drop the image's prebuilt third-party libraries and headers so every linked
# dependency comes from the pinned source tarballs built in the stages below.
# Emscripten's own sysroot archives (libc, compiler-rt, libc++, ...) stay: they
# are the pinned 4.0.10 toolchain runtime.
RUN set -eux; \
    S=/emsdk/upstream/emscripten/cache/sysroot; \
    rm -rf "$S/lib/cmake" "$S/lib/pkgconfig" "$S/lib/glib-2.0" "$S/lib/gio" \
           "$S/share/eigen3" "$S/share/glib-2.0"; \
    find "$S/lib" -maxdepth 1 -type f \( -name '*.a' -o -name '*.la' \) -delete; \
    rm -rf "$S/include/AL" "$S/include/Bindings" "$S/include/CGAL" \
           "$S/include/EGL" "$S/include/Eigen" "$S/include/GL" \
           "$S/include/GLES" "$S/include/GLES2" "$S/include/GLES3" \
           "$S/include/GLFW" "$S/include/KHR" "$S/include/SDL" \
           "$S/include/X11" "$S/include/boost" \
           "$S/include/double-conversion" "$S/include/eigen3" \
           "$S/include/fontconfig" "$S/include/freetype2" \
           "$S/include/glib-2.0" "$S/include/harfbuzz" \
           "$S/include/libxml2" "$S/include/mimalloc" "$S/include/uuid"; \
    rm -f "$S/include/ffi.h" "$S/include/ffitarget.h" \
          "$S/include/gmp.h" "$S/include/gmpxx.h" \
          "$S/include/mpf2mpfr.h" "$S/include/mpfr.h" \
          "$S/include/zip.h" "$S/include/zipconf.h" \
          "$S/include/zconf.h" "$S/include/zlib.h" \
          "$S/include/libintl.h" "$S/include/pcre2.h" \
          "$S/include/mimalloc-new-delete.h" \
          "$S/include/mimalloc-override.h" "$S/include/mimalloc.h"; \
    test ! -e "$S/lib/lib3mf.a"; \
    emcc --version | head -1 | grep -q ' 4.0.10 '

FROM toolchain AS boost
ARG BOOST_SHA256
COPY sources/boost-1.87.0.tar.xz /tmp/src.tar.xz
RUN set -eux; \
    echo "${BOOST_SHA256}  /tmp/src.tar.xz" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar.xz -C /src --strip-components=1; \
    sed -i -E 's/-fwasm-exceptions/-fexceptions/g; s/--experimental-wasm-threads//g' \
        /src/tools/build/src/tools/emscripten.jam; \
    cd /src; \
    ./bootstrap.sh; \
    ./b2 -j"$(nproc)" --disable-icu \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot \
        --with-filesystem --with-program_options --with-regex --with-system \
        address-model=32 \
        cxxflags="-std=c++17 -stdlib=libc++ -fexceptions" \
        install link=static linkflags="-stdlib=libc++ -fexceptions" \
        release runtime-link=static toolset=emscripten

FROM toolchain AS zlib
ARG ZLIB_SHA256
COPY sources/zlib-1.3.1.tar /tmp/src.tar
RUN set -eux; \
    echo "${ZLIB_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build \
        -DINSTALL_PKGCONFIG_DIR=/emsdk/upstream/emscripten/cache/sysroot/lib/pkgconfig/ \
        -DZLIB_BUILD_SHARED=OFF -DZLIB_BUILD_STATIC=ON \
        -DZLIB_BUILD_TESTING=OFF -DZLIB_BUILD_EXAMPLES=OFF; \
    cmake --build /build --target zlibstatic -j"$(nproc)"; cmake --install /build

FROM toolchain AS gmp
ARG GMP_SHA256
COPY sources/gmp-6.3.0.tar.xz /tmp/src.tar.xz
RUN set -eux; \
    echo "${GMP_SHA256}  /tmp/src.tar.xz" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar.xz -C /src --strip-components=1; \
    cd /src; \
    emconfigure ./configure --disable-assembly --host none --enable-cxx \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot HOST_CC=gcc; \
    make -j"$(nproc)"; make install

FROM toolchain AS mpfr
ARG MPFR_SHA256
COPY --from=gmp /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/mpfr-4.2.1.tar.xz /tmp/src.tar.xz
RUN set -eux; \
    echo "${MPFR_SHA256}  /tmp/src.tar.xz" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar.xz -C /src --strip-components=1; \
    cd /src; \
    emconfigure ./configure --host none \
        --with-gmp=/emsdk/upstream/emscripten/cache/sysroot \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot; \
    make -j"$(nproc)"; make install

FROM toolchain AS cgal
ARG CGAL_SHA256
COPY --from=boost /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=gmp /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=mpfr /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/cgal-6.0.1.tar.gz /tmp/src.tar.gz
RUN set -eux; \
    echo "${CGAL_SHA256}  /tmp/src.tar.gz" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar.gz -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja; \
    cmake --build /build --parallel; cmake --install /build

FROM toolchain AS eigen
ARG EIGEN_SHA256
COPY sources/eigen-5.0.1.tar /tmp/src.tar
RUN set -eux; \
    echo "${EIGEN_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja \
        -DCMAKE_INSTALL_PREFIX=/emsdk/upstream/emscripten/cache/sysroot \
        -DEIGEN_BUILD_DOC=OFF -DEIGEN_BUILD_TESTING=OFF; \
    cmake --build /build --parallel; cmake --install /build; \
    S=/emsdk/upstream/emscripten/cache/sysroot; \
    ln -sfn "$S/include/eigen3/Eigen" "$S/include/Eigen"

FROM toolchain AS libffi
ARG LIBFFI_SHA256
COPY sources/libffi-3.5.1.tar /tmp/src.tar
RUN set -eux; \
    echo "${LIBFFI_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    cd /src; ./autogen.sh; \
    emconfigure ./configure --host wasm32-unknown-linux \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot \
        --enable-static --disable-shared --disable-dependency-tracking \
        --disable-builddir --disable-multi-os-directory \
        --disable-raw-api --disable-docs; \
    emmake make -j"$(nproc)"; \
    emmake make install

FROM toolchain AS glib
ARG GLIB_SHA256
ARG GVDB_SHA256
ARG PROXY_LIBINTL_SHA256
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=libffi /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/glib-3994b220.tar /tmp/src.tar
COPY sources/gvdb-2b42fc75.tar.gz /tmp/gvdb.tar.gz
COPY sources/proxy-libintl-0.5.tar.gz /tmp/proxy-libintl.tar.gz
COPY emscripten-crossfile.meson /tmp/emscripten-crossfile.meson
RUN set -eux; \
    echo "${GLIB_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    echo "${GVDB_SHA256}  /tmp/gvdb.tar.gz" | sha256sum -c -; \
    echo "${PROXY_LIBINTL_SHA256}  /tmp/proxy-libintl.tar.gz" | sha256sum -c -; \
    mkdir -p /src /src/subprojects/gvdb /src/subprojects/proxy-libintl-0.5; \
    tar xf /tmp/src.tar -C /src --strip-components=1; \
    tar xf /tmp/gvdb.tar.gz -C /src/subprojects/gvdb --strip-components=1; \
    tar xf /tmp/proxy-libintl.tar.gz -C /src/subprojects/proxy-libintl-0.5 --strip-components=1; \
    meson setup /build /src \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot \
        --cross-file=/tmp/emscripten-crossfile.meson \
        --default-library=static --buildtype=release \
        --force-fallback-for=gvdb \
        -Dselinux=disabled -Dxattr=false -Dlibmount=disabled -Dnls=disabled \
        -Dtests=false -Dglib_assert=false -Dglib_checks=false; \
    meson install -C /build

FROM toolchain AS libzip
ARG LIBZIP_SHA256
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/libzip-1.11.4.tar /tmp/src.tar
RUN set -eux; \
    echo "${LIBZIP_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja \
        -DBUILD_OSSFUZZ=OFF -DBUILD_EXAMPLES=OFF -DBUILD_TOOLS=OFF \
        -DBUILD_SHARED_LIBS=OFF; \
    cmake --build /build --parallel; cmake --install /build

FROM toolchain AS libxml2
ARG LIBXML2_SHA256
COPY sources/libxml2-2.15.0.tar /tmp/src.tar
RUN set -eux; \
    echo "${LIBXML2_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja \
        -DBUILD_SHARED_LIBS=OFF -DLIBXML2_WITH_PYTHON=OFF \
        -DLIBXML2_WITH_LZMA=OFF -DLIBXML2_WITH_ZLIB=OFF \
        -DLIBXML2_WITH_TESTS=OFF -DLIBXML2_WITH_PROGRAMS=OFF; \
    cmake --build /build --parallel; cmake --install /build

FROM toolchain AS freetype
ARG FREETYPE_SHA256
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/freetype-2.13.3.tar /tmp/src.tar
RUN set -eux; \
    echo "${FREETYPE_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build \
        -DFT_REQUIRE_ZLIB=TRUE -DDISABLE_FORCE_DEBUG_POSTFIX=TRUE; \
    cmake --build /build -j"$(nproc)"; cmake --install /build

FROM toolchain AS fontconfig
ARG FONTCONFIG_SHA256
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=freetype /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=libxml2 /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/fontconfig-2.16.2.tar /tmp/src.tar
ENV FREETYPE_CFLAGS="-I/emsdk/upstream/emscripten/cache/sysroot/include/freetype2"
ENV FREETYPE_LIBS="-lfreetype -lz"
RUN set -eux; \
    echo "${FONTCONFIG_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    cd /src; \
    emconfigure ./autogen.sh --host none \
        --disable-docs --disable-shared --enable-static \
        --disable-cache-build --sysconfdir=/ --localstatedir=/ \
        --with-default-fonts=/fonts --enable-libxml2 \
        --prefix=/emsdk/upstream/emscripten/cache/sysroot; \
    emmake make -j"$(nproc)"; emmake make install

FROM toolchain AS harfbuzz
ARG HARFBUZZ_SHA256
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=freetype /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY sources/harfbuzz-11.2.1.tar /tmp/src.tar
RUN set -eux; \
    echo "${HARFBUZZ_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja \
        -DHB_HAVE_FREETYPE=ON -DHB_HAVE_GLIB=OFF \
        -DHB_BUILD_UTILS=OFF -DHB_BUILD_TESTS=OFF; \
    cmake --build /build --parallel; cmake --install /build

FROM toolchain AS doubleconversion
ARG DOUBLECONVERSION_SHA256
COPY sources/doubleconversion-3.3.0.tar /tmp/src.tar
RUN set -eux; \
    echo "${DOUBLECONVERSION_SHA256}  /tmp/src.tar" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar -C /src --strip-components=1; \
    emcmake cmake -S /src -B /build -G Ninja; \
    cmake --build /build --parallel; cmake --install /build

FROM toolchain AS openscad
ARG OPENSCAD_SHA256
COPY sources/openscad-2026.11-RC1.src.tar.gz /tmp/src.tar.gz
COPY patches/openscad-browser-engine.patch /tmp/openscad-browser-engine.patch
RUN set -eux; \
    echo "${OPENSCAD_SHA256}  /tmp/src.tar.gz" | sha256sum -c -; \
    mkdir -p /src; tar xf /tmp/src.tar.gz -C /src --strip-components=1; \
    cd /src; patch -p1 < /tmp/openscad-browser-engine.patch
COPY --from=boost /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=zlib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=gmp /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=mpfr /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=cgal /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=eigen /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=libffi /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=glib /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=libzip /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=libxml2 /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=freetype /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=fontconfig /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=harfbuzz /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
COPY --from=doubleconversion /emsdk/upstream/emscripten/cache/sysroot /emsdk/upstream/emscripten/cache/sysroot
RUN set -eux; \
    emcmake cmake -S /src -B /build -G Ninja \
        -DWASM_BUILD_TYPE=web -DCMAKE_BUILD_TYPE=Release \
        -DENABLE_TESTS=OFF -DENABLE_CAIRO=OFF -DNULLGL=ON \
        -DUSE_MIMALLOC=OFF -DEXPERIMENTAL=OFF -DSNAPSHOT=OFF \
        -DCMAKE_REQUIRE_FIND_PACKAGE_Lib3MF=OFF; \
    cmake --build /build -j"$(nproc)"; \
    mkdir -p /out; \
    cp /build/openscad.js /build/openscad.wasm \
       /build/openscad.wasm.map /out/
