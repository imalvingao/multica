/* Text analysis, lexicon matching, clause splitting and integer features
 * ported from tools/split-model/split_features.py.
 */
#ifndef SPLIT_WASM_FEATURES_H
#define SPLIT_WASM_FEATURES_H

#include "wasm_core.h"

/* ------------------------------------------------------------------ */
/* Lexicons                                                           */
/* ------------------------------------------------------------------ */

typedef struct {
    const uint32_t *off;
    const uint32_t *blen;
    const uint32_t *clen;
    const uint32_t *canon;
    const uint8_t *pool;
    const uint32_t *bstart;
    const uint32_t *bcount;
} Lex;

static const Lex LEX_ACTIONS = {
    LEX_ACTION_OFF, LEX_ACTION_BLEN, LEX_ACTION_CLEN, LEX_ACTION_CANON,
    LEX_ACTION_POOL, LEX_ACTION_BUCKET_START, LEX_ACTION_BUCKET_COUNT
};
static const Lex LEX_OBJECTS = {
    LEX_OBJECT_OFF, LEX_OBJECT_BLEN, LEX_OBJECT_CLEN, LEX_OBJECT_CANON,
    LEX_OBJECT_POOL, LEX_OBJECT_BUCKET_START, LEX_OBJECT_BUCKET_COUNT
};

#define ACTION_WORDS 2
#define OBJECT_WORDS 4

typedef struct {
    uint64_t w[ACTION_WORDS];
} ASet;

typedef struct {
    uint64_t w[OBJECT_WORDS];
} OSet;

static void match_lexicon(Str text, const Lex *lex, uint64_t *bits, uint32_t nwords) {
    for (uint32_t i = 0; i < nwords; i++) bits[i] = 0;
    uint32_t pos = 0;
    while (pos < text.n) {
        uint8_t b = text.p[pos];
        uint32_t st = lex->bstart[b];
        uint32_t cnt = lex->bcount[b];
        int matched = 0;
        for (uint32_t k = st; k < st + cnt; k++) {
            uint32_t bl = lex->blen[k];
            if (bl <= text.n - pos &&
                bytes_eq(text.p + pos, lex->pool + lex->off[k], bl)) {
                uint32_t c = lex->canon[k];
                bits[c >> 6] |= (uint64_t)1 << (c & 63u);
                pos += bl;
                matched = 1;
                break;
            }
        }
        if (!matched) {
            uint32_t l = utf8_seq_len(text.p[pos]);
            if (l > text.n - pos) l = text.n - pos;
            if (l == 0) l = 1;
            pos += l;
        }
    }
}

static uint32_t bits_count(const uint64_t *w, uint32_t nwords) {
    uint32_t c = 0;
    for (uint32_t i = 0; i < nwords; i++) {
        uint64_t x = w[i];
        while (x) {
            x &= x - 1u;
            c++;
        }
    }
    return c;
}

static uint32_t bits_and_count(const uint64_t *a, const uint64_t *b, uint32_t nwords) {
    uint32_t c = 0;
    for (uint32_t i = 0; i < nwords; i++) {
        uint64_t x = a[i] & b[i];
        while (x) {
            x &= x - 1u;
            c++;
        }
    }
    return c;
}

static uint32_t bits_or_count(const uint64_t *a, const uint64_t *b, uint32_t nwords) {
    uint32_t c = 0;
    for (uint32_t i = 0; i < nwords; i++) {
        uint64_t x = a[i] | b[i];
        while (x) {
            x &= x - 1u;
            c++;
        }
    }
    return c;
}

/* ------------------------------------------------------------------ */
/* Clause model                                                       */
/* ------------------------------------------------------------------ */

typedef struct {
    uint64_t *keys;
    uint32_t n;
    uint8_t ready;
} Ngram;

typedef struct {
    Str text;
    int32_t line;
    int32_t block;
    uint8_t bullet;
    uint8_t criteria;
    uint8_t lex_ready;
    uint8_t ng_ready;
    ASet acts;
    OSet objs;
    Ngram ng;
} Clause;

typedef struct {
    Clause *p;
    uint32_t n;
    uint32_t cap;
} ClauseVec;

static void cvec_init(ClauseVec *v, uint32_t cap) {
    if (cap < 8) cap = 8;
    v->p = (Clause *)xalloc(cap * (uint32_t)sizeof(Clause));
    v->n = 0;
    v->cap = cap;
}

static void cvec_push(ClauseVec *v, Clause c) {
    if (g_oom) return;
    if (v->n == v->cap) {
        uint32_t nc = v->cap * 2u;
        Clause *np = (Clause *)xalloc(nc * (uint32_t)sizeof(Clause));
        if (g_oom) return;
        memcpy(np, v->p, v->n * (uint32_t)sizeof(Clause));
        v->p = np;
        v->cap = nc;
    }
    v->p[v->n++] = c;
}

static Clause make_clause(Str text, int32_t line, int32_t block, int bullet, int criteria) {
    Clause c;
    memset(&c, 0, sizeof(c));
    c.text = text;
    c.line = line;
    c.block = block;
    c.bullet = (uint8_t)(bullet ? 1 : 0);
    c.criteria = (uint8_t)(criteria ? 1 : 0);
    return c;
}

static void analyze_clause(Clause *c) {
    if (!c->lex_ready) {
        match_lexicon(c->text, &LEX_ACTIONS, c->acts.w, ACTION_WORDS);
        match_lexicon(c->text, &LEX_OBJECTS, c->objs.w, OBJECT_WORDS);
        c->lex_ready = 1;
    }
}

static void build_ngrams(Clause *c) {
    if (c->ng_ready) return;
    c->ng.keys = 0;
    c->ng.n = 0;
    Str t = nfkc(c->text);
    CpVec cps;
    cpvec_init(&cps);
    uint32_t pos = 0;
    while (pos < t.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(t.p + pos, t.n - pos, &cp);
        if (step == 0) {
            cp = 0xFFFD;
            step = 1;
        }
        if (cp >= 'A' && cp <= 'Z') cp = cp - 'A' + 'a';
        int keep = (cp >= '0' && cp <= '9') || (cp >= 'a' && cp <= 'z') ||
                   (cp >= 0x4E00u && cp <= 0x9FFFu);
        if (keep) cpvec_push(&cps, cp);
        pos += step;
    }
    if (g_oom) {
        c->ng_ready = 1;
        return;
    }
    uint32_t count = 0;
    if (cps.n >= 2) count = cps.n - 1u;
    else if (cps.n == 1) count = 1;
    if (count == 0) {
        c->ng_ready = 1;
        return;
    }
    uint64_t *keys = (uint64_t *)xalloc(count * 8u);
    if (g_oom) {
        c->ng_ready = 1;
        return;
    }
    if (cps.n >= 2) {
        for (uint32_t i = 0; i < cps.n - 1u; i++) {
            keys[i] = ((uint64_t)cps.p[i] << 32) | (uint64_t)cps.p[i + 1u];
        }
    } else {
        keys[0] = (uint64_t)cps.p[0];
    }
    /* insertion sort */
    for (uint32_t i = 1; i < count; i++) {
        uint64_t k = keys[i];
        uint32_t j = i;
        while (j > 0 && keys[j - 1u] > k) {
            keys[j] = keys[j - 1u];
            j--;
        }
        keys[j] = k;
    }
    /* dedupe */
    uint32_t un = 0;
    for (uint32_t i = 0; i < count; i++) {
        if (un == 0 || keys[un - 1u] != keys[i]) keys[un++] = keys[i];
    }
    c->ng.keys = keys;
    c->ng.n = un;
    c->ng_ready = 1;
}

/* ------------------------------------------------------------------ */
/* Text split and normalization helpers                               */
/* ------------------------------------------------------------------ */

static const uint32_t PUNCT_STRIP[] = { 0xFF0C, 0x2C, 0x3001 };
static const uint32_t TITLE_LSTRIP[] = { 0xFF0C, 0x2C, 0x3001, 0x20 };
static const uint32_t TITLE_STRIP[] = { 0x3002, 0xFF01, 0xFF1F, 0x21, 0x3F, 0x20 };
static const uint32_t TERMINATORS[] = { 0x3002, 0xFF01, 0xFF1F, 0xFF1B, 0x21, 0x3F, 0x3B };
#define TERMINATOR_COUNT 7u

static int is_terminator(uint32_t cp) {
    return cp_in(cp, TERMINATORS, TERMINATOR_COUNT);
}

static int is_ws_byte(Str s, uint32_t pos) {
    uint32_t cp = 0;
    uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
    if (step == 0) return 0;
    return is_space_cp(cp);
}

static int is_cjk_numeral(uint32_t cp) {
    return cp == 0x4E00 || cp == 0x4E8C || cp == 0x4E09 || cp == 0x56DB || cp == 0x4E94 ||
           cp == 0x516D || cp == 0x4E03 || cp == 0x516B || cp == 0x4E5D || cp == 0x5341;
}

/* Returns byte offset after the bullet prefix, or 0 if no prefix matched. */
static uint32_t match_bullet_prefix(Str line) {
    uint32_t pos = 0;
    while (pos < line.n && is_ws_byte(line, pos)) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(line.p + pos, line.n - pos, &cp);
        pos += step ? step : 1;
    }
    if (pos >= line.n) return 0;
    uint32_t cp = 0;
    uint32_t step = utf8_decode(line.p + pos, line.n - pos, &cp);
    if (step == 0) return 0;
    uint32_t p = pos;
    int ok = 0;
    if (cp == '-' || cp == '*' || cp == 0x2022 || cp == 0x00B7) {
        p += step;
        ok = 1;
    } else if ((cp >= '0' && cp <= '9') || is_cjk_numeral(cp)) {
        if (cp >= '0' && cp <= '9') {
            while (p < line.n && line.p[p] >= '0' && line.p[p] <= '9') p++;
        } else {
            while (p < line.n) {
                uint32_t c2 = 0;
                uint32_t s2 = utf8_decode(line.p + p, line.n - p, &c2);
                if (s2 == 0 || !is_cjk_numeral(c2)) break;
                p += s2;
            }
        }
        if (p < line.n) {
            uint32_t c3 = 0;
            uint32_t s3 = utf8_decode(line.p + p, line.n - p, &c3);
            if (s3 && (c3 == '.' || c3 == 0x3001 || c3 == ')' || c3 == 0xFF09)) {
                p += s3;
                ok = 1;
            }
        }
    } else if (cp == '(' || cp == 0xFF08) {
        uint32_t close = (cp == '(') ? ')' : 0xFF09;
        p += step;
        uint32_t digits = 0;
        if (p < line.n && line.p[p] >= '0' && line.p[p] <= '9') {
            while (p < line.n && line.p[p] >= '0' && line.p[p] <= '9') { p++; digits++; }
        } else {
            while (p < line.n) {
                uint32_t c2 = 0;
                uint32_t s2 = utf8_decode(line.p + p, line.n - p, &c2);
                if (s2 == 0 || !is_cjk_numeral(c2)) break;
                p += s2;
                digits++;
            }
        }
        if (digits > 0 && p < line.n) {
            uint32_t c3 = 0;
            uint32_t s3 = utf8_decode(line.p + p, line.n - p, &c3);
            if (s3 && c3 == close) {
                p += s3;
                ok = 1;
            }
        }
    } else if (cp >= 0x2460u && cp <= 0x2469u) {
        p += step;
        ok = 1;
    }
    if (!ok) return 0;
    while (p < line.n && is_ws_byte(line, p)) {
        uint32_t c2 = 0;
        uint32_t s2 = utf8_decode(line.p + p, line.n - p, &c2);
        p += s2 ? s2 : 1;
    }
    return p;
}

static void push_piece(ClauseVec *out, Str raw, int32_t line_block, int bullet) {
    Str piece = strip_ws(raw);
    piece = strip_set(piece, PUNCT_STRIP, 3);
    piece = strip_ws(piece);
    if (piece.n > 0) {
        cvec_push(out, make_clause(piece, line_block, line_block, bullet, 0));
    }
}

static void split_sentences(Str s, int32_t line_block, int bullet, ClauseVec *out) {
    uint32_t pos = 0;
    uint32_t start = 0;
    while (pos < s.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(s.p + pos, s.n - pos, &cp);
        if (step == 0) {
            pos++;
            continue;
        }
        int delim = 0;
        int term = is_terminator(cp);
        if (term) {
            delim = 1;
        } else if (cp == '.') {
            uint32_t npos = pos + step;
            if (npos >= s.n) {
                delim = 1;
            } else {
                uint32_t c2 = 0;
                if (utf8_decode(s.p + npos, s.n - npos, &c2) > 0 && is_space_cp(c2)) delim = 1;
            }
        }
        if (!delim) {
            pos += step;
            continue;
        }
        push_piece(out, str_slice(s, start, pos), line_block, bullet);
        pos += step;
        if (term) {
            while (pos < s.n) {
                uint32_t c2 = 0;
                uint32_t s2 = utf8_decode(s.p + pos, s.n - pos, &c2);
                if (s2 == 0 || !is_terminator(c2)) break;
                pos += s2;
            }
        }
        start = pos;
    }
    push_piece(out, str_slice(s, start, s.n), line_block, bullet);
}

static void split_description_clauses(Str description, ClauseVec *out) {
    Str text = normalize_text(description);
    if (text.n == 0) return;
    int32_t bullet_block = -1;
    int32_t block = 0;
    uint32_t lstart = 0;
    while (lstart <= text.n) {
        uint32_t lend = lstart;
        while (lend < text.n && text.p[lend] != '\n') lend++;
        Str line = str_slice(text, lstart, lend);
        Str stripped = strip_ws(line);
        if (stripped.n == 0) {
            bullet_block = -1;
        } else {
            int bullet = 0;
            uint32_t m = match_bullet_prefix(line);
            if (m > 0) {
                bullet = 1;
                stripped = strip_ws(str_slice(line, m, line.n));
            }
            int32_t line_block;
            if (bullet) {
                if (bullet_block < 0) {
                    bullet_block = block;
                    block++;
                }
                line_block = bullet_block;
            } else {
                bullet_block = -1;
                line_block = block;
                block++;
            }
            split_sentences(stripped, line_block, bullet, out);
        }
        if (lend >= text.n) break;
        lstart = lend + 1u;
    }
}

/* ------------------------------------------------------------------ */
/* Summary cues                                                       */
/* ------------------------------------------------------------------ */

static const Str SUMMARY_PREFIX_CUES[] = {
    S_LIT("背景"),
    S_LIT("目标"),
    S_LIT("总体目标"),
    S_LIT("整体目标"),
    S_LIT("整体规划"),
    S_LIT("概述"),
    S_LIT("为了"),
    S_LIT("希望"),
    S_LIT("当前"),
    S_LIT("目前"),
    S_LIT("现状"),
    S_LIT("现阶段"),
    S_LIT("本需求"),
    S_LIT("本史诗"),
    S_LIT("本故事"),
    S_LIT("本次"),
    S_LIT("说明"),
    S_LIT("备注"),
    S_LIT("注意"),
    S_LIT("规划"),
    S_LIT("总体"),
    S_LIT("主要"),
    S_LIT("同时"),
    S_LIT("系统需兼容"),
    S_LIT("需兼容"),
};
#define SUMMARY_PREFIX_COUNT ((uint32_t)(sizeof(SUMMARY_PREFIX_CUES) / sizeof(SUMMARY_PREFIX_CUES[0])))

static const Str SUMMARY_SUBSTRING_CUES[] = {
    S_LIT("旨在"),
    S_LIT("总体目标"),
    S_LIT("整体目标"),
    S_LIT("不涉及"),
    S_LIT("不在本次"),
    S_LIT("无需"),
    S_LIT("保持不变"),
    S_LIT("范围外"),
};
#define SUMMARY_SUBSTRING_COUNT ((uint32_t)(sizeof(SUMMARY_SUBSTRING_CUES) / sizeof(SUMMARY_SUBSTRING_CUES[0])))

static int has_summary_cue(Str text) {
    for (uint32_t i = 0; i < SUMMARY_PREFIX_COUNT; i++) {
        if (str_startswith(text, SUMMARY_PREFIX_CUES[i])) return 1;
    }
    for (uint32_t i = 0; i < SUMMARY_SUBSTRING_COUNT; i++) {
        if (str_contains(text, SUMMARY_SUBSTRING_CUES[i])) return 1;
    }
    return 0;
}

/* ------------------------------------------------------------------ */
/* Features                                                           */
/* ------------------------------------------------------------------ */

enum {
    F_CL_BIAS = 0,
    F_CL_STEP_EPIC = 1,
    F_CL_STEP_STORY = 2,
    F_CL_STEP_ISSUE = 3,
    F_CL_STEP_SUB_ISSUE = 4,
    F_CL_HAS_ACTION = 5,
    F_CL_HAS_OBJECT = 6,
    F_CL_ACTION_COUNT = 7,
    F_CL_OBJECT_COUNT = 8,
    F_CL_ACTION_OBJ = 9,
    F_CL_LEN_SHORT = 10,
    F_CL_LEN_LONG = 11,
    F_CL_FIRST = 12,
    F_CL_LAST = 13,
    F_CL_BULLET = 14,
    F_CL_RELPOS = 15,
    F_CL_SUMMARY_CUE = 16,
    F_PR_BIAS = 17,
    F_PR_STEP_EPIC = 18,
    F_PR_STEP_STORY = 19,
    F_PR_STEP_ISSUE = 20,
    F_PR_STEP_SUB_ISSUE = 21,
    F_PR_NGRAM_JACCARD = 22,
    F_PR_NGRAM_OVERLAP = 23,
    F_PR_ACTION_JACCARD = 24,
    F_PR_OBJECT_JACCARD = 25,
    F_PR_ACTION_SHARED = 26,
    F_PR_OBJECT_SHARED = 27,
    F_PR_ACTION_COUNT = 28,
    F_PR_OBJECT_COUNT = 29,
    F_PR_BOTH_NO_ACTION = 30,
    F_PR_BOTH_NO_OBJECT = 31,
    F_PR_SAME_PARA = 32,
    F_PR_ADJACENT = 33,
    F_PR_POS_DIST = 34,
    F_PR_BULLET_BOTH = 35,
    F_PR_LEN_RATIO = 36
};

#define FEATURE_COUNT 37
#define FEATURE_SCALE SPLIT_FEATURE_SCALE

static int32_t norm_ratio(int64_t num, int64_t den) {
    if (den <= 0) return 0;
    return (int32_t)((num * (int64_t)FEATURE_SCALE) / den);
}

static void clause_features(const Clause *c, int step_idx, int32_t index, int32_t total, int32_t vec[FEATURE_COUNT]) {
    for (int i = 0; i < FEATURE_COUNT; i++) vec[i] = 0;
    Str text = c->text;
    Clause *mc = (Clause *)c;
    analyze_clause(mc);
    uint32_t na = bits_count(c->acts.w, ACTION_WORDS);
    uint32_t no = bits_count(c->objs.w, OBJECT_WORDS);
    vec[F_CL_BIAS] = FEATURE_SCALE;
    vec[F_CL_STEP_EPIC + step_idx] = FEATURE_SCALE;
    if (na > 0) vec[F_CL_HAS_ACTION] = FEATURE_SCALE;
    if (no > 0) vec[F_CL_HAS_OBJECT] = FEATURE_SCALE;
    vec[F_CL_ACTION_COUNT] = (int32_t)(na > 3u ? 3u : na) * (FEATURE_SCALE / 3);
    vec[F_CL_OBJECT_COUNT] = (int32_t)(no > 3u ? 3u : no) * (FEATURE_SCALE / 3);
    if (na > 0 && no > 0) vec[F_CL_ACTION_OBJ] = FEATURE_SCALE;
    uint32_t length = utf8_count_cp(text);
    if (length < 8u) vec[F_CL_LEN_SHORT] = FEATURE_SCALE;
    if (length > 40u) vec[F_CL_LEN_LONG] = FEATURE_SCALE;
    int is_criteria = c->criteria != 0;
    if (!is_criteria && index == 0) vec[F_CL_FIRST] = FEATURE_SCALE;
    if (!is_criteria && total > 0 && index == total - 1) vec[F_CL_LAST] = FEATURE_SCALE;
    if (c->bullet) vec[F_CL_BULLET] = FEATURE_SCALE;
    if (!is_criteria && index >= 0 && total > 1) vec[F_CL_RELPOS] = norm_ratio(index, total - 1);
    if (has_summary_cue(text)) vec[F_CL_SUMMARY_CUE] = FEATURE_SCALE;
}

static uint32_t ngram_intersect(const Ngram *a, const Ngram *b) {
    uint32_t i = 0, j = 0, n = 0;
    while (i < a->n && j < b->n) {
        if (a->keys[i] == b->keys[j]) {
            n++;
            i++;
            j++;
        } else if (a->keys[i] < b->keys[j]) {
            i++;
        } else {
            j++;
        }
    }
    return n;
}

static void pair_features(Clause *a, Clause *b, int step_idx, int32_t ia, int32_t ib, int32_t total,
                          int32_t vec[FEATURE_COUNT]) {
    for (int i = 0; i < FEATURE_COUNT; i++) vec[i] = 0;
    analyze_clause(a);
    analyze_clause(b);
    build_ngrams(a);
    build_ngrams(b);
    vec[F_PR_BIAS] = FEATURE_SCALE;
    vec[F_PR_STEP_EPIC + step_idx] = FEATURE_SCALE;
    uint32_t inter = ngram_intersect(&a->ng, &b->ng);
    uint32_t uni = a->ng.n + b->ng.n - inter;
    vec[F_PR_NGRAM_JACCARD] = norm_ratio(inter, uni);
    uint32_t min_n = 0;
    if (a->ng.n && b->ng.n) min_n = a->ng.n < b->ng.n ? a->ng.n : b->ng.n;
    vec[F_PR_NGRAM_OVERLAP] = norm_ratio(inter, min_n);
    uint32_t ai = bits_and_count(a->acts.w, b->acts.w, ACTION_WORDS);
    uint32_t au = bits_or_count(a->acts.w, b->acts.w, ACTION_WORDS);
    uint32_t oi = bits_and_count(a->objs.w, b->objs.w, OBJECT_WORDS);
    uint32_t ou = bits_or_count(a->objs.w, b->objs.w, OBJECT_WORDS);
    vec[F_PR_ACTION_JACCARD] = norm_ratio(ai, au);
    vec[F_PR_OBJECT_JACCARD] = norm_ratio(oi, ou);
    vec[F_PR_ACTION_SHARED] = ai ? FEATURE_SCALE : 0;
    vec[F_PR_OBJECT_SHARED] = oi ? FEATURE_SCALE : 0;
    vec[F_PR_ACTION_COUNT] = (int32_t)(ai > 2u ? 2u : ai) * (FEATURE_SCALE / 2);
    vec[F_PR_OBJECT_COUNT] = (int32_t)(oi > 2u ? 2u : oi) * (FEATURE_SCALE / 2);
    if (a->acts.w[0] == 0 && a->acts.w[1] == 0 && b->acts.w[0] == 0 && b->acts.w[1] == 0) {
        vec[F_PR_BOTH_NO_ACTION] = FEATURE_SCALE;
    }
    int obj_a_empty = (a->objs.w[0] | a->objs.w[1] | a->objs.w[2] | a->objs.w[3]) == 0;
    int obj_b_empty = (b->objs.w[0] | b->objs.w[1] | b->objs.w[2] | b->objs.w[3]) == 0;
    if (obj_a_empty && obj_b_empty) vec[F_PR_BOTH_NO_OBJECT] = FEATURE_SCALE;
    if (!a->criteria && !b->criteria) {
        if (a->line == b->line && !a->bullet && !b->bullet) {
            vec[F_PR_SAME_PARA] = FEATURE_SCALE;
        }
        int diff = ia - ib;
        if (diff < 0) diff = -diff;
        if (a->bullet && b->bullet && a->block == b->block && ia >= 0 && diff == 1) {
            vec[F_PR_ADJACENT] = FEATURE_SCALE;
        }
        if (ia >= 0 && ib >= 0 && diff == 1) {
            vec[F_PR_ADJACENT] = FEATURE_SCALE;
        }
        if (ia >= 0 && ib >= 0 && total > 1) {
            vec[F_PR_POS_DIST] = norm_ratio(diff, total - 1);
        }
    }
    if (a->bullet && b->bullet) vec[F_PR_BULLET_BOTH] = FEATURE_SCALE;
    uint32_t la = utf8_count_cp(a->text);
    uint32_t lb = utf8_count_cp(b->text);
    uint32_t smaller = la <= lb ? la : lb;
    uint32_t larger = la <= lb ? lb : la;
    vec[F_PR_LEN_RATIO] = norm_ratio(smaller, larger);
}

static int64_t vec_score(const int32_t vec[FEATURE_COUNT]) {
    int64_t s = 0;
    for (int i = 0; i < FEATURE_COUNT; i++) {
        s += (int64_t)SPLIT_WEIGHTS[i] * (int64_t)vec[i];
    }
    return s;
}

/* ------------------------------------------------------------------ */
/* Titles                                                             */
/* ------------------------------------------------------------------ */

static const Str LEAD_INS[] = {
    S_LIT("系统应该"),
    S_LIT("系统应"),
    S_LIT("系统需要"),
    S_LIT("系统需"),
    S_LIT("系统可"),
    S_LIT("系统支持"),
    S_LIT("系统"),
    S_LIT("支持"),
    S_LIT("实现"),
    S_LIT("提供"),
    S_LIT("具备"),
    S_LIT("允许"),
    S_LIT("可以"),
    S_LIT("能够"),
    S_LIT("需要"),
    S_LIT("应"),
    S_LIT("可"),
    S_LIT("用户可"),
    S_LIT("用户能够"),
    S_LIT("用户"),
    S_LIT("管理员可"),
    S_LIT("管理员"),
    S_LIT("对"),
};
#define LEAD_IN_COUNT ((uint32_t)(sizeof(LEAD_INS) / sizeof(LEAD_INS[0])))

static const uint32_t TITLE_SEPS[] = { 0xFF0C, 0x2C, 0xFF1B, 0x3B, 0xFF1A, 0x3A };

static Str extract_title_span(Str clause_text) {
    Str text = normalize_text(clause_text);
    uint32_t m = match_bullet_prefix(text);
    if (m > 0) text = str_slice(text, m, text.n);
    text = strip_ws(text);
    int changed = 1;
    while (changed) {
        changed = 0;
        uint32_t text_cp = utf8_count_cp(text);
        for (uint32_t i = 0; i < LEAD_IN_COUNT; i++) {
            Str lead = LEAD_INS[i];
            uint32_t lead_cp = utf8_count_cp(lead);
            if (str_startswith(text, lead) && text_cp > lead_cp + 2u) {
                text = str_slice(text, lead.n, text.n);
                text = lstrip_set(text, TITLE_LSTRIP, 4);
                changed = 1;
                break;
            }
        }
    }
    for (uint32_t si = 0; si < 6; si++) {
        uint32_t cp_index = 0;
        uint32_t pos = 0;
        uint32_t cut = 0;
        uint32_t cut_index = 0;
        int found = 0;
        while (pos < text.n) {
            uint32_t cp = 0;
            uint32_t step = utf8_decode(text.p + pos, text.n - pos, &cp);
            if (step == 0) step = 1;
            if (cp == TITLE_SEPS[si]) {
                found = 1;
                cut = pos;
                cut_index = cp_index;
                break;
            }
            pos += step;
            cp_index++;
        }
        if (found && cut_index > 0) {
            text = str_slice(text, 0, cut);
            break;
        }
    }
    text = strip_set(text, TITLE_STRIP, 6);
    if (utf8_count_cp(text) > 30u) text = utf8_prefix_cp(text, 30u);
    return text;
}

static Str normalize_title(Str title) {
    Buf b;
    buf_init(&b, title.n + 4u);
    uint32_t pos = 0;
    while (pos < title.n) {
        uint32_t cp = 0;
        uint32_t step = utf8_decode(title.p + pos, title.n - pos, &cp);
        if (step == 0) {
            pos++;
            continue;
        }
        if (cp >= 'A' && cp <= 'Z') cp = cp - 'A' + 'a';
        int keep = (cp >= '0' && cp <= '9') || (cp >= 'a' && cp <= 'z') ||
                   (cp >= 0x4E00u && cp <= 0x9FFFu);
        if (keep) {
            uint8_t tmp[4];
            uint32_t len = utf8_encode(cp, tmp);
            buf_put(&b, tmp, len);
        }
        pos += step;
    }
    if (g_oom) return str_empty();
    return buf_str(&b);
}

#endif
