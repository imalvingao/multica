/* Freestanding runtime core for the split-model wasm32 module: libc-free
 * primitives, bump allocator, UTF-8 helpers, NFKC normalization and a small
 * UTF-8 JSON parser. No imports, no WASI, no floating point.
 */
#ifndef SPLIT_WASM_CORE_H
#define SPLIT_WASM_CORE_H

#include <stdint.h>
#include <stddef.h>
#include "generated_data.h"

/* ------------------------------------------------------------------ */
/* libc-free primitives                                               */
/* ------------------------------------------------------------------ */

void *memset(void *dst, int c, unsigned long n) {
    uint8_t *d = (uint8_t *)dst;
    for (unsigned long i = 0; i < n; i++) d[i] = (uint8_t)c;
    return dst;
}

void *memcpy(void *dst, const void *src, unsigned long n) {
    uint8_t *d = (uint8_t *)dst;
    const uint8_t *s = (const uint8_t *)src;
    for (unsigned long i = 0; i < n; i++) d[i] = s[i];
    return dst;
}

void *memmove(void *dst, const void *src, unsigned long n) {
    uint8_t *d = (uint8_t *)dst;
    const uint8_t *s = (const uint8_t *)src;
    if (d < s) {
        for (unsigned long i = 0; i < n; i++) d[i] = s[i];
    } else if (d > s) {
        for (unsigned long i = n; i > 0; i--) d[i - 1] = s[i - 1];
    }
    return dst;
}

int memcmp(const void *a, const void *b, unsigned long n) {
    const uint8_t *x = (const uint8_t *)a;
    const uint8_t *y = (const uint8_t *)b;
    for (unsigned long i = 0; i < n; i++) {
        if (x[i] != y[i]) return (int)x[i] - (int)y[i];
    }
    return 0;
}

static int bytes_eq(const uint8_t *a, const uint8_t *b, uint32_t n) {
    for (uint32_t i = 0; i < n; i++) {
        if (a[i] != b[i]) return 0;
    }
    return 1;
}

/* ------------------------------------------------------------------ */
/* String slices and output buffers                                   */
/* ------------------------------------------------------------------ */

typedef struct {
    const uint8_t *p;
    uint32_t n;
} Str;

#define S_LIT(x) { (const uint8_t *)(x), (uint32_t)(sizeof(x) - 1) }
#define S_CONST(x) ((Str){ (const uint8_t *)(x), (uint32_t)(sizeof(x) - 1) })

static Str str_empty(void) {
    Str s;
    s.p = (const uint8_t *)"";
    s.n = 0;
    return s;
}

static int str_eq(Str a, Str b) {
    return a.n == b.n && (a.n == 0 || bytes_eq(a.p, b.p, a.n));
}

static int str_startswith(Str s, Str prefix) {
    if (prefix.n > s.n) return 0;
    return prefix.n == 0 || bytes_eq(s.p, prefix.p, prefix.n);
}

static int str_contains(Str s, Str needle) {
    if (needle.n == 0) return 1;
    if (needle.n > s.n) return 0;
    for (uint32_t i = 0; i + needle.n <= s.n; i++) {
        if (bytes_eq(s.p + i, needle.p, needle.n)) return 1;
    }
    return 0;
}

static Str str_slice(Str s, uint32_t start, uint32_t end) {
    Str r;
    r.p = s.p + start;
    r.n = end >= start ? end - start : 0;
    return r;
}

/* ------------------------------------------------------------------ */
/* Bump arena backed by linear memory                                 */
/* ------------------------------------------------------------------ */

extern unsigned char __heap_base;

static uint32_t g_bump;
static int g_oom;
static uint8_t g_fail_guard[256];

static uint32_t mem_bytes(void) {
    return (uint32_t)__builtin_wasm_memory_size(0) * 65536u;
}

static uint32_t heap_start(void) {
    uint32_t a = (uint32_t)(uintptr_t)&__heap_base;
    return (a + 7u) & ~7u;
}

static void *xalloc(uint32_t n) {
    if (g_oom) return g_fail_guard;
    if (g_bump == 0) g_bump = heap_start();
    uint32_t sz = (n + 7u) & ~7u;
    if (sz == 0) sz = 8;
    uint32_t p = g_bump;
    uint64_t need = (uint64_t)p + (uint64_t)sz;
    uint64_t have = (uint64_t)mem_bytes();
    if (need > have) {
        uint64_t extra = need - have;
        uint32_t pages = (uint32_t)((extra + 65535u) / 65536u);
        if (__builtin_wasm_memory_grow(0, (size_t)pages) == (size_t)-1) {
            g_oom = 1;
            return g_fail_guard;
        }
    }
    g_bump = (uint32_t)need;
    return (void *)(uintptr_t)p;
}

static void *xcalloc(uint32_t n) {
    void *p = xalloc(n);
    if (!g_oom) memset(p, 0, n);
    return p;
}

typedef struct {
    uint8_t *p;
    uint32_t n;
    uint32_t cap;
} Buf;

static void buf_init(Buf *b, uint32_t cap) {
    if (cap < 16) cap = 16;
    b->p = (uint8_t *)xalloc(cap);
    b->n = 0;
    b->cap = cap;
}

static void buf_reserve(Buf *b, uint32_t extra) {
    if (g_oom) return;
    uint64_t need = (uint64_t)b->n + (uint64_t)extra;
    if (need <= (uint64_t)b->cap) return;
    uint32_t nc = b->cap ? b->cap : 16;
    while ((uint64_t)nc < need) {
        nc *= 2;
    }
    uint8_t *np = (uint8_t *)xalloc(nc);
    if (g_oom) return;
    if (b->n) memcpy(np, b->p, b->n);
    b->p = np;
    b->cap = nc;
}

static void buf_put(Buf *b, const void *src, uint32_t n) {
    if (n == 0) return;
    buf_reserve(b, n);
    if (g_oom) return;
    memcpy(b->p + b->n, src, n);
    b->n += n;
}

static void buf_puts(Buf *b, const char *s) {
    uint32_t n = 0;
    while (s[n]) n++;
    buf_put(b, s, n);
}

static void buf_putc(Buf *b, uint8_t c) {
    buf_put(b, &c, 1);
}

static void buf_put_int(Buf *b, int64_t v) {
    uint8_t tmp[24];
    int i = 0;
    uint64_t uv;
    if (v < 0) {
        buf_putc(b, '-');
        uv = (uint64_t)(-(v + 1)) + 1u;
    } else {
        uv = (uint64_t)v;
    }
    if (uv == 0) {
        buf_putc(b, '0');
        return;
    }
    while (uv > 0) {
        tmp[i++] = (uint8_t)('0' + (uv % 10));
        uv /= 10;
    }
    while (i > 0) buf_putc(b, tmp[--i]);
}

static Str buf_str(Buf *b) {
    Str s;
    s.p = b->p;
    s.n = b->n;
    return s;
}

/* ------------------------------------------------------------------ */
/* UTF-8 helpers                                                      */
/* ------------------------------------------------------------------ */

static uint32_t utf8_decode(const uint8_t *p, uint32_t avail, uint32_t *cp) {
    if (avail == 0) {
        *cp = 0;
        return 0;
    }
    uint8_t b0 = p[0];
    if (b0 < 0x80) {
        *cp = b0;
        return 1;
    }
    if ((b0 & 0xE0) == 0xC0) {
        if (avail < 2 || (p[1] & 0xC0) != 0x80) return 0;
        uint32_t c = ((uint32_t)(b0 & 0x1F) << 6) | (uint32_t)(p[1] & 0x3F);
        if (c < 0x80) return 0;
        *cp = c;
        return 2;
    }
    if ((b0 & 0xF0) == 0xE0) {
        if (avail < 3 || (p[1] & 0xC0) != 0x80 || (p[2] & 0xC0) != 0x80) return 0;
        uint32_t c = ((uint32_t)(b0 & 0x0F) << 12) | ((uint32_t)(p[1] & 0x3F) << 6) | (uint32_t)(p[2] & 0x3F);
        if (c < 0x800 || (c >= 0xD800 && c <= 0xDFFF)) return 0;
        *cp = c;
        return 3;
    }
    if ((b0 & 0xF8) == 0xF0) {
        if (avail < 4 || (p[1] & 0xC0) != 0x80 || (p[2] & 0xC0) != 0x80 || (p[3] & 0xC0) != 0x80) return 0;
        uint32_t c = ((uint32_t)(b0 & 0x07) << 18) | ((uint32_t)(p[1] & 0x3F) << 12) |
                     ((uint32_t)(p[2] & 0x3F) << 6) | (uint32_t)(p[3] & 0x3F);
        if (c < 0x10000 || c > 0x10FFFF) return 0;
        *cp = c;
        return 4;
    }
    return 0;
}

static uint32_t utf8_encode(uint32_t cp, uint8_t *out) {
    if (cp < 0x80) {
        out[0] = (uint8_t)cp;
        return 1;
    }
    if (cp < 0x800) {
        out[0] = (uint8_t)(0xC0 | (cp >> 6));
        out[1] = (uint8_t)(0x80 | (cp & 0x3F));
        return 2;
    }
    if (cp < 0x10000) {
        out[0] = (uint8_t)(0xE0 | (cp >> 12));
        out[1] = (uint8_t)(0x80 | ((cp >> 6) & 0x3F));
        out[2] = (uint8_t)(0x80 | (cp & 0x3F));
        return 3;
    }
    out[0] = (uint8_t)(0xF0 | (cp >> 18));
    out[1] = (uint8_t)(0x80 | ((cp >> 12) & 0x3F));
    out[2] = (uint8_t)(0x80 | ((cp >> 6) & 0x3F));
    out[3] = (uint8_t)(0x80 | (cp & 0x3F));
    return 4;
}

static uint32_t utf8_seq_len(uint8_t b0) {
    if (b0 < 0x80) return 1;
    if ((b0 & 0xE0) == 0xC0) return 2;
    if ((b0 & 0xF0) == 0xE0) return 3;
    if ((b0 & 0xF8) == 0xF0) return 4;
    return 1;
}

static uint32_t utf8_count_cp(Str s) {
    uint32_t pos = 0;
    uint32_t count = 0;
    while (pos < s.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) {
            pos += 1;
        } else {
            pos += step;
        }
        count++;
    }
    return count;
}

static Str utf8_prefix_cp(Str s, uint32_t max_cp) {
    uint32_t pos = 0;
    uint32_t count = 0;
    while (pos < s.n && count < max_cp) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) step = 1;
        pos += step;
        count++;
    }
    return str_slice(s, 0, pos);
}

static int is_space_cp(uint32_t cp) {
    uint32_t lo = 0, hi = SPACE_CP_COUNT;
    while (lo < hi) {
        uint32_t mid = (lo + hi) / 2;
        if (SPACE_CPS[mid] < cp) lo = mid + 1;
        else hi = mid;
    }
    return lo < SPACE_CP_COUNT && SPACE_CPS[lo] == cp;
}

static int cp_in(uint32_t cp, const uint32_t *set, uint32_t n) {
    for (uint32_t i = 0; i < n; i++) {
        if (set[i] == cp) return 1;
    }
    return 0;
}

/* Strip leading/trailing whitespace (Python str.strip() semantics). */
static Str strip_ws(Str s) {
    uint32_t pos = 0;
    uint32_t start = s.n;
    uint32_t end = 0;
    while (pos < s.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) step = 1;
        if (!is_space_cp(cp)) {
            if (start == s.n) start = pos;
            end = pos + step;
        }
        pos += step;
    }
    if (start == s.n || end == 0) return str_empty();
    return str_slice(s, start, end);
}

/* Strip any codepoint from set from both ends. */
static Str strip_set(Str s, const uint32_t *set, uint32_t nset) {
    uint32_t pos = 0;
    uint32_t start = s.n;
    uint32_t end = 0;
    while (pos < s.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) step = 1;
        if (!cp_in(cp, set, nset)) {
            if (start == s.n) start = pos;
            end = pos + step;
        }
        pos += step;
    }
    if (start == s.n || end == 0) return str_empty();
    return str_slice(s, start, end);
}

static Str lstrip_set(Str s, const uint32_t *set, uint32_t nset) {
    uint32_t pos = 0;
    while (pos < s.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) step = 1;
        if (!cp_in(cp, set, nset)) break;
        pos += step;
    }
    return str_slice(s, pos, s.n);
}

/* ------------------------------------------------------------------ */
/* NFKC (tables generated from Python unicodedata)                    */
/* ------------------------------------------------------------------ */

typedef struct {
    uint32_t *p;
    uint32_t n;
    uint32_t cap;
} CpVec;

static void cpvec_init(CpVec *v) {
    v->cap = 16;
    v->n = 0;
    v->p = (uint32_t *)xalloc(v->cap * 4u);
}

static void cpvec_push(CpVec *v, uint32_t cp) {
    if (g_oom) return;
    if (v->n == v->cap) {
        uint32_t nc = v->cap * 2u;
        uint32_t *np = (uint32_t *)xalloc(nc * 4u);
        if (g_oom) return;
        if (v->n) memcpy(np, v->p, v->n * 4u);
        v->p = np;
        v->cap = nc;
    }
    v->p[v->n++] = cp;
}

static uint32_t ccc_of(uint32_t cp) {
    uint32_t lo = 0, hi = CCC_COUNT;
    while (lo < hi) {
        uint32_t mid = (lo + hi) / 2;
        if (CCC_CP[mid] < cp) lo = mid + 1;
        else hi = mid;
    }
    if (lo < CCC_COUNT && CCC_CP[lo] == cp) return (uint32_t)CCC_VALUE[lo];
    return 0;
}

static uint32_t compose_pair(uint32_t a, uint32_t b) {
    /* Hangul L + V */
    if (a >= 0x1100 && a <= 0x1112 && b >= 0x1161 && b <= 0x1175) {
        uint32_t li = a - 0x1100;
        uint32_t vi = b - 0x1161;
        return 0xAC00 + (li * 21 + vi) * 28;
    }
    /* Hangul LV + T */
    if (a >= 0xAC00 && a <= 0xD7A3 && ((a - 0xAC00) % 28) == 0 && b >= 0x11A8 && b <= 0x11C2) {
        return a + (b - 0x11A7);
    }
    uint32_t lo = 0, hi = COMP_COUNT;
    while (lo < hi) {
        uint32_t mid = (lo + hi) / 2;
        if (COMP_A[mid] < a || (COMP_A[mid] == a && COMP_B[mid] < b)) lo = mid + 1;
        else hi = mid;
    }
    if (lo < COMP_COUNT && COMP_A[lo] == a && COMP_B[lo] == b) return COMP_CP[lo];
    return 0;
}

static void push_nfkd(uint32_t cp, CpVec *v) {
    if (cp >= 0xAC00 && cp <= 0xD7A3) {
        uint32_t s = cp - 0xAC00;
        uint32_t li = s / 588u;
        uint32_t vi = (s % 588u) / 28u;
        uint32_t ti = s % 28u;
        cpvec_push(v, 0x1100u + li);
        cpvec_push(v, 0x1161u + vi);
        if (ti > 0) cpvec_push(v, 0x11A7u + ti);
        return;
    }
    uint32_t lo = 0, hi = NFKD_SINGLE_COUNT;
    while (lo < hi) {
        uint32_t mid = (lo + hi) / 2;
        if (NFKD_SINGLE_CP[mid] < cp) lo = mid + 1;
        else hi = mid;
    }
    if (lo < NFKD_SINGLE_COUNT && NFKD_SINGLE_CP[lo] == cp) {
        cpvec_push(v, NFKD_SINGLE_MAPPED[lo]);
        return;
    }
    lo = 0;
    hi = NFKD_MULTI_COUNT;
    while (lo < hi) {
        uint32_t mid = (lo + hi) / 2;
        if (NFKD_MULTI_CP[mid] < cp) lo = mid + 1;
        else hi = mid;
    }
    if (lo < NFKD_MULTI_COUNT && NFKD_MULTI_CP[lo] == cp) {
        uint32_t off = NFKD_MULTI_OFF[lo];
        uint32_t len = NFKD_MULTI_LEN[lo];
        for (uint32_t i = 0; i < len; i++) cpvec_push(v, NFKD_POOL[off + i]);
        return;
    }
    cpvec_push(v, cp);
}

static Str nfkc(Str in) {
    if (in.n == 0) return str_empty();
    CpVec v;
    cpvec_init(&v);
    uint32_t pos = 0;
    while (pos < in.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(in.p + pos, in.n - pos, &cp);
        if (step == 0) {
            cp = 0xFFFD;
            step = 1;
        }
        push_nfkd(cp, &v);
        pos += step;
    }
    if (g_oom) return str_empty();
    /* Canonical ordering: stable sort combining marks by ccc. */
    for (uint32_t i = 1; i < v.n; i++) {
        uint32_t cc = ccc_of(v.p[i]);
        if (cc == 0) continue;
        uint32_t cp = v.p[i];
        uint32_t j = i;
        while (j > 0) {
            uint32_t pcc = ccc_of(v.p[j - 1]);
            if (pcc == 0 || pcc <= cc) break;
            v.p[j] = v.p[j - 1];
            j--;
        }
        v.p[j] = cp;
    }
    /* Canonical composition. */
    uint32_t outn = 0;
    int32_t starter = -1;
    uint32_t last_cc = 0;
    for (uint32_t i = 0; i < v.n; i++) {
        uint32_t cp = v.p[i];
        uint32_t cc = ccc_of(cp);
        if (starter >= 0) {
            int adjacent = (outn == (uint32_t)starter + 1u);
            int unblocked = adjacent || (cc != 0 && last_cc < cc);
            if (unblocked) {
                uint32_t comp = compose_pair(v.p[starter], cp);
                if (comp != 0) {
                    v.p[starter] = comp;
                    continue;
                }
            }
        }
        v.p[outn++] = cp;
        if (cc == 0) {
            starter = (int32_t)(outn - 1u);
            last_cc = 0;
        } else {
            last_cc = cc;
        }
    }
    /* Encode back to UTF-8. */
    Buf b;
    buf_init(&b, outn * 3u + 8u);
    for (uint32_t i = 0; i < outn; i++) {
        uint8_t tmp[4];
        uint32_t len = utf8_encode(v.p[i], tmp);
        buf_put(&b, tmp, len);
    }
    if (g_oom) return str_empty();
    return buf_str(&b);
}

static Str normalize_text(Str text) {
    Str t = nfkc(text);
    Buf b;
    buf_init(&b, t.n + 8u);
    uint32_t i = 0;
    while (i < t.n) {
        if (t.p[i] == '\r') {
            buf_putc(&b, '\n');
            if (i + 1 < t.n && t.p[i + 1] == '\n') i += 2;
            else i += 1;
        } else {
            buf_putc(&b, t.p[i]);
            i += 1;
        }
    }
    if (g_oom) return str_empty();
    return strip_ws(buf_str(&b));
}

/* ------------------------------------------------------------------ */
/* Minimal JSON parser (UTF-8, full string escape decoding)           */
/* ------------------------------------------------------------------ */

typedef struct {
    const uint8_t *p;
    uint32_t n;
    uint32_t pos;
} Json;

static void json_ws(Json *j) {
    while (j->pos < j->n) {
        uint8_t c = j->p[j->pos];
        if (c == ' ' || c == '\t' || c == '\n' || c == '\r') j->pos++;
        else break;
    }
}

static int json_peek(Json *j, uint8_t *out) {
    json_ws(j);
    if (j->pos >= j->n) return 0;
    *out = j->p[j->pos];
    return 1;
}

static int json_expect(Json *j, uint8_t c) {
    uint8_t got;
    if (!json_peek(j, &got) || got != c) return 0;
    j->pos++;
    return 1;
}

static int json_hex4(Json *j, uint32_t *out) {
    if (j->pos + 4 > j->n) return 0;
    uint32_t v = 0;
    for (uint32_t i = 0; i < 4; i++) {
        uint8_t c = j->p[j->pos + i];
        uint32_t d;
        if (c >= '0' && c <= '9') d = (uint32_t)(c - '0');
        else if (c >= 'a' && c <= 'f') d = (uint32_t)(c - 'a' + 10);
        else if (c >= 'A' && c <= 'F') d = (uint32_t)(c - 'A' + 10);
        else return 0;
        v = (v << 4) | d;
    }
    j->pos += 4;
    *out = v;
    return 1;
}

/* Parses a JSON string. If out != NULL the decoded bytes are allocated. */
static int json_string(Json *j, Str *out) {
    if (!json_expect(j, '"')) return 0;
    Buf b;
    buf_init(&b, 32);
    while (j->pos < j->n) {
        uint8_t c = j->p[j->pos];
        if (c == '"') {
            j->pos++;
            if (g_oom) return 0;
            if (out) *out = buf_str(&b);
            return 1;
        }
        if (c == '\\') {
            j->pos++;
            if (j->pos >= j->n) return 0;
            uint8_t e = j->p[j->pos++];
            uint8_t tmp[4];
            uint32_t len = 1;
            switch (e) {
                case '"': tmp[0] = '"'; break;
                case '\\': tmp[0] = '\\'; break;
                case '/': tmp[0] = '/'; break;
                case 'b': tmp[0] = 0x08; break;
                case 'f': tmp[0] = 0x0C; break;
                case 'n': tmp[0] = '\n'; break;
                case 'r': tmp[0] = '\r'; break;
                case 't': tmp[0] = '\t'; break;
                case 'u': {
                    uint32_t u = 0;
                    if (!json_hex4(j, &u)) return 0;
                    if (u >= 0xD800 && u <= 0xDBFF) {
                        if (j->pos + 2 > j->n || j->p[j->pos] != '\\' || j->p[j->pos + 1] != 'u') return 0;
                        j->pos += 2;
                        uint32_t lo = 0;
                        if (!json_hex4(j, &lo)) return 0;
                        if (lo < 0xDC00 || lo > 0xDFFF) return 0;
                        u = 0x10000u + ((u - 0xD800u) << 10) + (lo - 0xDC00u);
                    } else if (u >= 0xDC00 && u <= 0xDFFF) {
                        return 0;
                    }
                    len = utf8_encode(u, tmp);
                    break;
                }
                default:
                    return 0;
            }
            buf_put(&b, tmp, len);
            if (g_oom) return 0;
            continue;
        }
        if (c < 0x20) return 0;
        uint32_t cp = 0;
        uint32_t step = utf8_decode(j->p + j->pos, j->n - j->pos, &cp);
        if (step == 0) return 0;
        buf_put(&b, j->p + j->pos, step);
        if (g_oom) return 0;
        j->pos += step;
    }
    return 0;
}

static int json_skip_value(Json *j, int depth);

static int json_skip_number(Json *j) {
    if (j->pos < j->n && j->p[j->pos] == '-') j->pos++;
    uint32_t start = j->pos;
    while (j->pos < j->n && j->p[j->pos] >= '0' && j->p[j->pos] <= '9') j->pos++;
    if (j->pos == start) return 0;
    if (j->pos < j->n && j->p[j->pos] == '.') {
        j->pos++;
        uint32_t f = j->pos;
        while (j->pos < j->n && j->p[j->pos] >= '0' && j->p[j->pos] <= '9') j->pos++;
        if (j->pos == f) return 0;
    }
    if (j->pos < j->n && (j->p[j->pos] == 'e' || j->p[j->pos] == 'E')) {
        j->pos++;
        if (j->pos < j->n && (j->p[j->pos] == '+' || j->p[j->pos] == '-')) j->pos++;
        uint32_t e = j->pos;
        while (j->pos < j->n && j->p[j->pos] >= '0' && j->p[j->pos] <= '9') j->pos++;
        if (j->pos == e) return 0;
    }
    return 1;
}

static int json_skip_value(Json *j, int depth) {
    if (depth > 32) return 0;
    uint8_t c;
    if (!json_peek(j, &c)) return 0;
    if (c == '"') return json_string(j, 0);
    if (c == '{') {
        j->pos++;
        uint8_t close;
        if (!json_peek(j, &close)) return 0;
        if (close == '}') {
            j->pos++;
            return 1;
        }
        for (;;) {
            if (!json_string(j, 0)) return 0;
            if (!json_expect(j, ':')) return 0;
            if (!json_skip_value(j, depth + 1)) return 0;
            if (!json_peek(j, &close)) return 0;
            if (close == ',') {
                j->pos++;
                continue;
            }
            if (close == '}') {
                j->pos++;
                return 1;
            }
            return 0;
        }
    }
    if (c == '[') {
        j->pos++;
        uint8_t close;
        if (!json_peek(j, &close)) return 0;
        if (close == ']') {
            j->pos++;
            return 1;
        }
        for (;;) {
            if (!json_skip_value(j, depth + 1)) return 0;
            if (!json_peek(j, &close)) return 0;
            if (close == ',') {
                j->pos++;
                continue;
            }
            if (close == ']') {
                j->pos++;
                return 1;
            }
            return 0;
        }
    }
    if (c == 't') {
        if (j->pos + 4 <= j->n && bytes_eq(j->p + j->pos, (const uint8_t *)"true", 4)) {
            j->pos += 4;
            return 1;
        }
        return 0;
    }
    if (c == 'f') {
        if (j->pos + 5 <= j->n && bytes_eq(j->p + j->pos, (const uint8_t *)"false", 5)) {
            j->pos += 5;
            return 1;
        }
        return 0;
    }
    if (c == 'n') {
        if (j->pos + 4 <= j->n && bytes_eq(j->p + j->pos, (const uint8_t *)"null", 4)) {
            j->pos += 4;
            return 1;
        }
        return 0;
    }
    return json_skip_number(j);
}

/* Parse an integer token; sets *is_null if token is null. */
static int json_int(Json *j, int64_t *out, int *is_null) {
    uint8_t c;
    if (!json_peek(j, &c)) return 0;
    if (c == 'n') {
        if (j->pos + 4 <= j->n && bytes_eq(j->p + j->pos, (const uint8_t *)"null", 4)) {
            j->pos += 4;
            *is_null = 1;
            return 1;
        }
        return 0;
    }
    *is_null = 0;
    int neg = 0;
    if (c == '-') {
        neg = 1;
        j->pos++;
        if (!json_peek(j, &c)) return 0;
    }
    if (c < '0' || c > '9') return 0;
    int64_t v = 0;
    while (j->pos < j->n && j->p[j->pos] >= '0' && j->p[j->pos] <= '9') {
        v = v * 10 + (int64_t)(j->p[j->pos] - '0');
        j->pos++;
    }
    if (j->pos < j->n && (j->p[j->pos] == '.' || j->p[j->pos] == 'e' || j->p[j->pos] == 'E')) {
        return 0;
    }
    *out = neg ? -v : v;
    return 1;
}

#endif
