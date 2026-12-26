# Builds the Windows and Linux desktop apps, which need a C compiler for the
# system web view (WebView2 on Windows, WebKitGTK on Linux), and llama.cpp
# for Linux from its pinned tag (cmake, git, and the Vulkan headers and
# shader compiler).
FROM golang:1.26-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential pkg-config mingw-w64 \
      cmake git libvulkan-dev glslc spirv-headers \
      libgtk-3-dev libwebkit2gtk-4.0-dev libwebkit2gtk-4.1-dev \
      xvfb imagemagick x11-apps dbus-x11 \
    && rm -rf /var/lib/apt/lists/*
# The web view module asks for WebKitGTK 4.0 by name. Newer systems ship only
# 4.1, the same functions with a newer network library, so with this folder
# in PKG_CONFIG_PATH the module gets 4.1 under the name it asks for.
RUN mkdir -p /opt/webkit41 && cp /usr/lib/*/pkgconfig/webkit2gtk-4.1.pc /opt/webkit41/webkit2gtk-4.0.pc
WORKDIR /src
# Debian 12's Vulkan headers (1.3.239) are too old for llama.cpp's Vulkan
# backend, so newer ones (headers only; the loader stays Debian's) go into
# /usr/local, from Khronos' pinned SDK tag with its commit checked.
RUN git init -q /tmp/vkh && cd /tmp/vkh \
    && git fetch -q --depth 1 https://github.com/KhronosGroup/Vulkan-Headers refs/tags/vulkan-sdk-1.4.341.0 \
    && git checkout -q FETCH_HEAD \
    && test "$(git rev-parse HEAD)" = b5c8f996196ba4aa6d8f97e52b5d3b6e70f7e4e2 \
    && cmake -S . -B b -DCMAKE_INSTALL_PREFIX=/usr/local >/dev/null && cmake --install b >/dev/null \
    && rm -rf /tmp/vkh
