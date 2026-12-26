/* Missing from Debian's mingw-w64 headers; WebView2.h needs it. This is
   the whole of Microsoft's definition. */
#ifndef __eventtoken_h__
#define __eventtoken_h__
#include <stdint.h>
typedef struct EventRegistrationToken {
    int64_t value;
} EventRegistrationToken;
#endif
