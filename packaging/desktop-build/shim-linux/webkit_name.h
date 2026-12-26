// The web view module finds the WebKitGTK already loaded into the app by the
// name "libwebkit2gtk-4.x.so". Only development packages install that name:
// on anyone else's computer it finds nothing, its replies never reach the
// page, and every window stays blank. This also tries the names people have.
// The module asks twice: whether it is loaded, then for a handle to it.
#ifndef TRACE_ENGINE_WEBKIT_NAME_H
#define TRACE_ENGINE_WEBKIT_NAME_H
#include <dlfcn.h>
#include <string.h>

static inline void *trace_engine_dlopen(const char *name, int flags) {
  void *lib = dlopen(name, flags);
  if (lib || !name) {
    return lib;
  }
  if (!strcmp(name, "libwebkit2gtk-4.1.so")) {
    return dlopen("libwebkit2gtk-4.1.so.0", flags);
  }
  if (!strcmp(name, "libwebkit2gtk-4.0.so")) {
    return dlopen("libwebkit2gtk-4.0.so.37", flags);
  }
  return nullptr;
}
#define dlopen trace_engine_dlopen
#endif
