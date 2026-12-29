// Turns H.264 into pictures with the decoder that comes with Windows.
typedef struct te_dec te_dec;

// te_dec_new is a decoder for pictures w by h, or NULL without one here.
te_dec *te_dec_new(int w, int h);
// te_dec_feed gives it one picture, with start codes. It returns 1 when out,
// w*h*3/2 bytes of NV12, has the newest, 0 for not yet, -1 when it failed.
int te_dec_feed(te_dec *d, const unsigned char *data, int len, unsigned char *out);
void te_dec_free(te_dec *d);
