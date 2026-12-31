/* Split-restricted-v1 restricted inference module (wasm32 freestanding).
 *
 * Port of tools/split-model/split_model.py with the exact integer feature and
 * clustering rules of split_features.py. Input is the sandbox envelope
 * {"step": "...", "input": SplitLayerInput}; output is a strict split.v1 JSON
 * object in linear memory, or an empty result (0) for deterministic refusal.
 */
#include "wasm_core.h"
#include "wasm_features.h"

/* ------------------------------------------------------------------ */
/* Layer input structures                                             */
/* ------------------------------------------------------------------ */

typedef struct {
    Str key;
    Str title;
    Str description;
    Str *criteria;
    uint32_t ncrit;
    uint32_t ccrit;
} ParentIn;

typedef struct {
    uint32_t *members;
    uint32_t nm;
    uint32_t cm;
    int64_t *mscores;
    uint32_t nms;
    uint32_t cms;
    uint32_t rep_idx;
    int64_t rep_score;
    Str *crit;
    uint32_t ncrit;
    uint32_t ccrit;
    Str title;
    int64_t confidence;
} Cluster;

typedef struct {
    Str key;
    Str title;
    Str description;
    ClauseVec desc;
    Cluster *clusters;
    uint32_t ncl;
} ParentGen;

typedef struct {
    Str step;
    int has_step;
    ParentIn *parents;
    uint32_t nparents;
    uint32_t cparents;
    int64_t quota;
} LayerInput;

static void parent_add_criteria(ParentIn *p, Str s) {
    if (g_oom) return;
    if (p->ncrit == p->ccrit) {
        uint32_t nc = p->ccrit ? p->ccrit * 2u : 4u;
        Str *np = (Str *)xalloc(nc * (uint32_t)sizeof(Str));
        if (g_oom) return;
        if (p->ncrit) memcpy(np, p->criteria, p->ncrit * (uint32_t)sizeof(Str));
        p->criteria = np;
        p->ccrit = nc;
    }
    p->criteria[p->ncrit++] = s;
}

static void layer_add_parent(LayerInput *li, ParentIn p) {
    if (g_oom) return;
    if (li->nparents == li->cparents) {
        uint32_t nc = li->cparents ? li->cparents * 2u : 4u;
        ParentIn *np = (ParentIn *)xalloc(nc * (uint32_t)sizeof(ParentIn));
        if (g_oom) return;
        if (li->nparents) memcpy(np, li->parents, li->nparents * (uint32_t)sizeof(ParentIn));
        li->parents = np;
        li->cparents = nc;
    }
    li->parents[li->nparents++] = p;
}

static int parse_parent(Json *j, ParentIn *p) {
    p->key = str_empty();
    p->title = str_empty();
    p->description = str_empty();
    p->criteria = 0;
    p->ncrit = 0;
    p->ccrit = 0;
    if (!json_expect(j, '{')) return 0;
    uint8_t c;
    if (!json_peek(j, &c)) return 0;
    if (c == '}') {
        j->pos++;
        return 1;
    }
    for (;;) {
        Str k;
        if (!json_string(j, &k)) return 0;
        if (!json_expect(j, ':')) return 0;
        if (str_eq(k, S_CONST("key"))) {
            if (!json_string(j, &p->key)) return 0;
        } else if (str_eq(k, S_CONST("title"))) {
            if (!json_string(j, &p->title)) return 0;
        } else if (str_eq(k, S_CONST("description"))) {
            if (!json_string(j, &p->description)) return 0;
        } else if (str_eq(k, S_CONST("criteria"))) {
            uint8_t v;
            if (!json_peek(j, &v)) return 0;
            if (v == 'n') {
                if (j->pos + 4 <= j->n && bytes_eq(j->p + j->pos, (const uint8_t *)"null", 4)) {
                    j->pos += 4;
                } else {
                    return 0;
                }
            } else if (v == '[') {
                j->pos++;
                uint8_t e;
                if (!json_peek(j, &e)) return 0;
                if (e == ']') {
                    j->pos++;
                } else {
                    for (;;) {
                        Str s;
                        if (!json_string(j, &s)) return 0;
                        parent_add_criteria(p, s);
                        if (!json_peek(j, &e)) return 0;
                        if (e == ',') {
                            j->pos++;
                            continue;
                        }
                        if (e == ']') {
                            j->pos++;
                            break;
                        }
                        return 0;
                    }
                }
            } else {
                if (!json_skip_value(j, 0)) return 0;
            }
        } else {
            if (!json_skip_value(j, 0)) return 0;
        }
        if (!json_peek(j, &c)) return 0;
        if (c == ',') {
            j->pos++;
            continue;
        }
        if (c == '}') {
            j->pos++;
            return 1;
        }
        return 0;
    }
}

static int parse_layer_input(Str raw, Str top_step, LayerInput *li) {
    memset(li, 0, sizeof(*li));
    li->step = top_step;
    li->quota = 100;
    li->parents = 0;
    Json j;
    j.p = raw.p;
    j.n = raw.n;
    j.pos = 0;
    if (!json_expect(&j, '{')) return 0;
    uint8_t c;
    if (!json_peek(&j, &c)) return 0;
    if (c != '}') {
        for (;;) {
            Str k;
            if (!json_string(&j, &k)) return 0;
            if (!json_expect(&j, ':')) return 0;
            if (str_eq(k, S_CONST("step"))) {
                if (!json_string(&j, &li->step)) return 0;
                li->has_step = 1;
            } else if (str_eq(k, S_CONST("remaining_quota"))) {
                int64_t q = 0;
                int is_null = 0;
                if (!json_int(&j, &q, &is_null)) return 0;
                if (!is_null) li->quota = q;
            } else if (str_eq(k, S_CONST("parents"))) {
                uint8_t v;
                if (!json_peek(&j, &v)) return 0;
                if (v == 'n') {
                    if (j.pos + 4 <= j.n && bytes_eq(j.p + j.pos, (const uint8_t *)"null", 4)) {
                        j.pos += 4;
                    } else {
                        return 0;
                    }
                } else if (v == '[') {
                    j.pos++;
                    uint8_t e;
                    if (!json_peek(&j, &e)) return 0;
                    if (e == ']') {
                        j.pos++;
                    } else {
                        for (;;) {
                            ParentIn p;
                            if (!parse_parent(&j, &p)) return 0;
                            layer_add_parent(li, p);
                            if (!json_peek(&j, &e)) return 0;
                            if (e == ',') {
                                j.pos++;
                                continue;
                            }
                            if (e == ']') {
                                j.pos++;
                                break;
                            }
                            return 0;
                        }
                    }
                } else {
                    if (!json_skip_value(&j, 0)) return 0;
                }
            } else {
                if (!json_skip_value(&j, 0)) return 0;
            }
            if (!json_peek(&j, &c)) return 0;
            if (c == ',') {
                j.pos++;
                continue;
            }
            if (c == '}') break;
            return 0;
        }
    }
    if (!json_expect(&j, '}')) return 0;
    json_ws(&j);
    if (j.pos != j.n) return 0;
    if (!li->has_step || li->step.n == 0) return 0;
    return 1;
}

static int parse_envelope(Str raw, LayerInput *li) {
    Json env;
    env.p = raw.p;
    env.n = raw.n;
    env.pos = 0;
    if (!json_expect(&env, '{')) return 0;
    Str top_step = str_empty();
    int has_input = 0;
    Str input_raw = str_empty();
    uint8_t c;
    if (!json_peek(&env, &c)) return 0;
    if (c != '}') {
        for (;;) {
            Str k;
            if (!json_string(&env, &k)) return 0;
            if (!json_expect(&env, ':')) return 0;
            if (str_eq(k, S_CONST("step"))) {
                if (!json_string(&env, &top_step)) return 0;
            } else if (str_eq(k, S_CONST("input"))) {
                json_ws(&env);
                uint32_t start = env.pos;
                if (!json_skip_value(&env, 0)) return 0;
                input_raw = str_slice(raw, start, env.pos);
                has_input = 1;
            } else {
                if (!json_skip_value(&env, 0)) return 0;
            }
            if (!json_peek(&env, &c)) return 0;
            if (c == ',') {
                env.pos++;
                continue;
            }
            if (c == '}') break;
            return 0;
        }
    }
    if (!json_expect(&env, '}')) return 0;
    json_ws(&env);
    if (env.pos != env.n) return 0;
    if (!has_input) return 0;
    return parse_layer_input(input_raw, top_step, li);
}

/* ------------------------------------------------------------------ */
/* Clustering                                                         */
/* ------------------------------------------------------------------ */

static void cluster_push(Cluster *c, uint32_t member, int64_t score) {
    if (g_oom) return;
    if (c->nm == c->cm) {
        uint32_t nc = c->cm ? c->cm * 2u : 4u;
        uint32_t *np = (uint32_t *)xalloc(nc * 4u);
        if (g_oom) return;
        if (c->nm) memcpy(np, c->members, c->nm * 4u);
        c->members = np;
        c->cm = nc;
    }
    if (c->nms == c->cms) {
        uint32_t nc = c->cms ? c->cms * 2u : 4u;
        int64_t *np = (int64_t *)xalloc(nc * 8u);
        if (g_oom) return;
        if (c->nms) memcpy(np, c->mscores, c->nms * 8u);
        c->mscores = np;
        c->cms = nc;
    }
    c->members[c->nm++] = member;
    c->mscores[c->nms++] = score;
}

static void cluster_add_crit(Cluster *c, Str text) {
    for (uint32_t i = 0; i < c->ncrit; i++) {
        if (str_eq(c->crit[i], text)) return;
    }
    if (c->ncrit == c->ccrit) {
        uint32_t nc = c->ccrit ? c->ccrit * 2u : 4u;
        Str *np = (Str *)xalloc(nc * (uint32_t)sizeof(Str));
        if (g_oom) return;
        if (c->ncrit) memcpy(np, c->crit, c->ncrit * (uint32_t)sizeof(Str));
        c->crit = np;
        c->ccrit = nc;
    }
    c->crit[c->ncrit++] = text;
}

static void sort_members_unique(uint32_t *arr, uint32_t *n) {
    uint32_t len = *n;
    for (uint32_t i = 1; i < len; i++) {
        uint32_t v = arr[i];
        uint32_t j = i;
        while (j > 0 && arr[j - 1u] > v) {
            arr[j] = arr[j - 1u];
            j--;
        }
        arr[j] = v;
    }
    uint32_t un = 0;
    for (uint32_t i = 0; i < len; i++) {
        if (un == 0 || arr[un - 1u] != arr[i]) arr[un++] = arr[i];
    }
    *n = un;
}

static int generate_parent(int step_idx, ParentIn *p, ParentGen *g) {
    memset(g, 0, sizeof(*g));
    g->key = p->key;
    cvec_init(&g->desc, 8);
    split_description_clauses(p->description, &g->desc);
    if (g->desc.n == 0) return 0;
    uint32_t total = g->desc.n;

    ClauseVec crit;
    cvec_init(&crit, 4);
    for (uint32_t i = 0; i < p->ncrit; i++) {
        Str t = normalize_text(p->criteria[i]);
        if (t.n > 0) cvec_push(&crit, make_clause(t, -1, -1, 0, 1));
    }

    int64_t *scores = (int64_t *)xalloc(total * 8u);
    if (g_oom) return 0;
    for (uint32_t i = 0; i < total; i++) {
        int32_t vec[FEATURE_COUNT];
        clause_features(&g->desc.p[i], step_idx, (int32_t)i, (int32_t)total, vec);
        scores[i] = vec_score(vec);
    }

    Cluster *clusters = (Cluster *)xcalloc(total * (uint32_t)sizeof(Cluster));
    if (g_oom) return 0;
    uint32_t ncl = 0;
    for (uint32_t i = 0; i < total; i++) {
        if (scores[i] < SPLIT_CLAUSE_THRESHOLD) continue;
        int best_found = 0;
        uint32_t best_idx = 0;
        int64_t best_sc = 0;
        for (uint32_t ci = 0; ci < ncl; ci++) {
            int pair_found = 0;
            int64_t pair_best = 0;
            for (uint32_t mi = 0; mi < clusters[ci].nm; mi++) {
                uint32_t j = clusters[ci].members[mi];
                int32_t vec[FEATURE_COUNT];
                pair_features(&g->desc.p[i], &g->desc.p[j], step_idx, (int32_t)i, (int32_t)j,
                              (int32_t)total, vec);
                int64_t sc = vec_score(vec);
                if (!pair_found || sc > pair_best) {
                    pair_best = sc;
                    pair_found = 1;
                }
            }
            if (pair_found && (!best_found || pair_best > best_sc)) {
                best_sc = pair_best;
                best_idx = ci;
                best_found = 1;
            }
        }
        if (best_found && best_sc >= SPLIT_PAIR_THRESHOLD) {
            cluster_push(&clusters[best_idx], i, scores[i]);
            if (scores[i] > clusters[best_idx].rep_score) {
                clusters[best_idx].rep_score = scores[i];
                clusters[best_idx].rep_idx = i;
            }
        } else {
            Cluster *c = &clusters[ncl];
            memset(c, 0, sizeof(*c));
            c->rep_idx = i;
            c->rep_score = scores[i];
            cluster_push(c, i, scores[i]);
            ncl++;
        }
    }
    if (ncl == 0) return 0;

    /* stable sort clusters by first member ascending */
    for (uint32_t i = 1; i < ncl; i++) {
        Cluster tmp = clusters[i];
        uint32_t j = i;
        while (j > 0 && clusters[j - 1u].members[0] > tmp.members[0]) {
            clusters[j] = clusters[j - 1u];
            j--;
        }
        clusters[j] = tmp;
    }

    for (uint32_t ci = 0; ci < ncl; ci++) {
        Cluster *c = &clusters[ci];
        Str title = extract_title_span(g->desc.p[c->rep_idx].text);
        if (title.n == 0) title = utf8_prefix_cp(g->desc.p[c->rep_idx].text, 30);
        c->title = title;
        int64_t conf = c->mscores[0];
        for (uint32_t mi = 1; mi < c->nms; mi++) {
            if (c->mscores[mi] > conf) conf = c->mscores[mi];
        }
        c->confidence = conf;
    }

    /* duplicate-title collapse */
    Cluster *dedup = (Cluster *)xcalloc(ncl * (uint32_t)sizeof(Cluster));
    Str *seen_norm = (Str *)xcalloc(ncl * (uint32_t)sizeof(Str));
    uint32_t *seen_idx = (uint32_t *)xcalloc(ncl * 4u);
    if (g_oom) return 0;
    uint32_t nseen = 0;
    uint32_t dn = 0;
    for (uint32_t ci = 0; ci < ncl; ci++) {
        Cluster *c = &clusters[ci];
        Str norm = normalize_title(c->title);
        uint32_t existing = 0;
        int found = 0;
        if (norm.n > 0) {
            for (uint32_t si = 0; si < nseen; si++) {
                if (str_eq(seen_norm[si], norm)) {
                    existing = seen_idx[si];
                    found = 1;
                    break;
                }
            }
        }
        if (found) {
            Cluster *e = &dedup[existing];
            for (uint32_t mi = 0; mi < c->nm; mi++) {
                cluster_push(e, c->members[mi], c->mscores[mi]);
            }
            sort_members_unique(e->members, &e->nm);
            if (c->confidence > e->confidence) e->confidence = c->confidence;
            for (uint32_t mi = 0; mi < c->ncrit; mi++) {
                cluster_add_crit(e, c->crit[mi]);
            }
            continue;
        }
        if (norm.n > 0) {
            seen_norm[nseen] = norm;
            seen_idx[nseen] = dn;
            nseen++;
        }
        dedup[dn] = *c;
        dn++;
    }
    g->clusters = dedup;
    g->ncl = dn;

    /* acceptance clause assignment */
    for (uint32_t wi = 0; wi < crit.n; wi++) {
        uint32_t best_cluster = 0;
        int best_set = 0;
        int64_t best_score = 0;
        for (uint32_t ci = 0; ci < dn; ci++) {
            Cluster *c = &g->clusters[ci];
            for (uint32_t mi = 0; mi < c->nm; mi++) {
                uint32_t j = c->members[mi];
                int32_t vec[FEATURE_COUNT];
                pair_features(&crit.p[wi], &g->desc.p[j], step_idx, -1, (int32_t)j,
                              (int32_t)total, vec);
                int64_t sc = vec_score(vec);
                if (!best_set || sc > best_score) {
                    best_score = sc;
                    best_cluster = ci;
                    best_set = 1;
                }
            }
        }
        cluster_add_crit(&g->clusters[best_cluster], crit.p[wi].text);
    }

    g->title = normalize_text(p->title);
    g->description = normalize_text(p->description);
    return 1;
}

/* ------------------------------------------------------------------ */
/* JSON output helpers                                                */
/* ------------------------------------------------------------------ */

static const char HEX_DIGITS[] = "0123456789abcdef";

static void json_escape(Buf *b, Str s) {
    buf_putc(b, '"');
    for (uint32_t i = 0; i < s.n; i++) {
        uint8_t c = s.p[i];
        switch (c) {
            case '"': buf_puts(b, "\\\""); break;
            case '\\': buf_puts(b, "\\\\"); break;
            case 0x08: buf_puts(b, "\\b"); break;
            case 0x0C: buf_puts(b, "\\f"); break;
            case '\n': buf_puts(b, "\\n"); break;
            case '\r': buf_puts(b, "\\r"); break;
            case '\t': buf_puts(b, "\\t"); break;
            default:
                if (c < 0x20) {
                    char esc[6];
                    esc[0] = '\\';
                    esc[1] = 'u';
                    esc[2] = '0';
                    esc[3] = '0';
                    esc[4] = HEX_DIGITS[(c >> 4) & 0xF];
                    esc[5] = HEX_DIGITS[c & 0xF];
                    buf_put(b, esc, 6);
                } else {
                    buf_putc(b, c);
                }
                break;
        }
    }
    buf_putc(b, '"');
}

static Str build_reason(uint32_t *members, uint32_t nmembers, int64_t score) {
    Buf b;
    buf_init(&b, 96);
    buf_puts(&b, "由父文本");
    for (uint32_t i = 0; i < nmembers; i++) {
        if (i > 0) buf_puts(&b, "、");
        buf_puts(&b, "第");
        buf_put_int(&b, (int64_t)members[i] + 1);
        buf_puts(&b, "句");
    }
    if (nmembers == 1) {
        buf_puts(&b, "提取目标（分组置信分 ");
    } else {
        buf_puts(&b, "同目标归并（动作/对象与字符重合度聚类，分组置信分 ");
    }
    buf_put_int(&b, score);
    buf_puts(&b, "）");
    if (g_oom) return str_empty();
    return buf_str(&b);
}

static Str join_clauses(const ParentGen *g, const uint32_t *members, uint32_t nmembers) {
    Buf b;
    buf_init(&b, 64);
    Str last = str_empty();
    int have = 0;
    for (uint32_t i = 0; i < nmembers; i++) {
        Str t = strip_ws(g->desc.p[members[i]].text);
        if (t.n == 0) continue;
        if (have && str_eq(last, t)) continue;
        if (have) buf_puts(&b, "；");
        buf_put(&b, t.p, t.n);
        last = t;
        have = 1;
    }
    if (g_oom) return str_empty();
    return buf_str(&b);
}

static void write_item(Buf *out, Str parent, Str title, Str description,
                       const Str *criteria, uint32_t ncrit, Str reason) {
    buf_puts(out, "{\"parent\":");
    json_escape(out, parent);
    buf_puts(out, ",\"fields\":{\"title\":");
    json_escape(out, title);
    if (description.n > 0) {
        buf_puts(out, ",\"description\":");
        json_escape(out, description);
    }
    if (ncrit > 0) {
        buf_puts(out, ",\"criteria\":[");
        for (uint32_t i = 0; i < ncrit; i++) {
            if (i > 0) buf_putc(out, ',');
            json_escape(out, criteria[i]);
        }
        buf_putc(out, ']');
    }
    buf_puts(out, "},\"reason\":");
    json_escape(out, reason);
    buf_putc(out, '}');
}

/* ------------------------------------------------------------------ */
/* Generation                                                         */
/* ------------------------------------------------------------------ */

typedef struct {
    uint32_t p_index;
    uint32_t first_member;
    int64_t confidence;
    Cluster *cluster;
} Extra;

static int sort_cluster_ptrs(Cluster *arr, uint32_t n) {
    for (uint32_t i = 1; i < n; i++) {
        Cluster tmp = arr[i];
        uint32_t j = i;
        while (j > 0) {
            Cluster *prev = &arr[j - 1u];
            int before = 0;
            if (prev->confidence < tmp.confidence) before = 1;
            else if (prev->confidence == tmp.confidence && prev->members[0] > tmp.members[0]) before = 1;
            if (!before) break;
            arr[j] = arr[j - 1u];
            j--;
        }
        arr[j] = tmp;
    }
    return 1;
}

static int sort_cluster_ptr_array(Cluster **arr, uint32_t n) {
    for (uint32_t i = 1; i < n; i++) {
        Cluster *tmp = arr[i];
        uint32_t j = i;
        while (j > 0 && arr[j - 1u]->members[0] > tmp->members[0]) {
            arr[j] = arr[j - 1u];
            j--;
        }
        arr[j] = tmp;
    }
    return 1;
}

static int stable_sort_clusters_by_first(Cluster *arr, uint32_t n) {
    (void)sort_cluster_ptrs;
    for (uint32_t i = 1; i < n; i++) {
        Cluster tmp = arr[i];
        uint32_t j = i;
        while (j > 0 && arr[j - 1u].members[0] > tmp.members[0]) {
            arr[j] = arr[j - 1u];
            j--;
        }
        arr[j] = tmp;
    }
    return 1;
}

static int generate_output(LayerInput *li, Buf *out) {
    const Str STEPS[4] = { S_CONST("epic"), S_CONST("story"), S_CONST("issue"), S_CONST("sub_issue") };
    int step_idx = -1;
    for (int i = 0; i < 4; i++) {
        if (str_eq(li->step, STEPS[i])) {
            step_idx = i;
            break;
        }
    }
    if (step_idx < 0) return 0;
    if (li->nparents == 0) return 0;
    if (li->quota < (int64_t)li->nparents) return 0;

    ParentGen *gens = (ParentGen *)xcalloc(li->nparents * (uint32_t)sizeof(ParentGen));
    if (g_oom) return 0;
    for (uint32_t i = 0; i < li->nparents; i++) {
        if (!generate_parent(step_idx, &li->parents[i], &gens[i])) return 0;
    }

    Buf body;
    buf_init(&body, 256);
    int first_item = 1;

    if (str_eq(li->step, S_CONST("issue"))) {
        for (uint32_t gi = 0; gi < li->nparents; gi++) {
            ParentGen *g = &gens[gi];
            uint32_t cap = 0;
            for (uint32_t ci = 0; ci < g->ncl; ci++) cap += g->clusters[ci].nm;
            uint32_t *members = (uint32_t *)xalloc((cap ? cap : 1u) * 4u);
            uint32_t nm = 0;
            for (uint32_t ci = 0; ci < g->ncl; ci++) {
                Cluster *c = &g->clusters[ci];
                for (uint32_t mi = 0; mi < c->nm; mi++) members[nm++] = c->members[mi];
            }
            sort_members_unique(members, &nm);

            /* criteria in cluster order sorted by first member */
            Cluster *sorted = (Cluster *)xalloc(g->ncl * (uint32_t)sizeof(Cluster));
            memcpy(sorted, g->clusters, g->ncl * (uint32_t)sizeof(Cluster));
            stable_sort_clusters_by_first(sorted, g->ncl);
            Str *crits = (Str *)xalloc((li->parents[gi].ncrit ? li->parents[gi].ncrit : 1u) * (uint32_t)sizeof(Str));
            uint32_t ncrits = 0;
            for (uint32_t ci = 0; ci < g->ncl; ci++) {
                for (uint32_t k = 0; k < sorted[ci].ncrit; k++) {
                    Str t = sorted[ci].crit[k];
                    int dup = 0;
                    for (uint32_t q = 0; q < ncrits; q++) {
                        if (str_eq(crits[q], t)) {
                            dup = 1;
                            break;
                        }
                    }
                    if (!dup) crits[ncrits++] = t;
                }
            }

            uint32_t best_member = 0;
            int best_set = 0;
            int64_t best_score = 0;
            for (uint32_t mi = 0; mi < nm; mi++) {
                uint32_t idx = members[mi];
                int64_t sc = 0;
                for (uint32_t ci = 0; ci < g->ncl; ci++) {
                    Cluster *c = &g->clusters[ci];
                    int found = 0;
                    uint32_t pos = 0;
                    for (uint32_t k = 0; k < c->nm; k++) {
                        if (c->members[k] == idx) {
                            pos = k;
                            found = 1;
                            break;
                        }
                    }
                    if (found) {
                        sc = pos < c->nms ? c->mscores[pos] : 0;
                        break;
                    }
                }
                if (!best_set || sc > best_score) {
                    best_score = sc;
                    best_member = idx;
                    best_set = 1;
                }
            }
            Str title = g->title;
            if (title.n == 0) title = extract_title_span(g->desc.p[best_member].text);
            if (title.n == 0) title = utf8_prefix_cp(g->desc.p[best_member].text, 30);
            Str description = join_clauses(g, members, nm);
            Str reason = build_reason(members, nm, best_set ? best_score : 0);
            if (!first_item) buf_putc(&body, ',');
            first_item = 0;
            write_item(&body, g->key, title, description, crits, ncrits, reason);
        }
    } else {
        typedef struct {
            uint32_t count;
            uint32_t cap;
            Cluster **items;
        } Pick;
        Pick *picks = (Pick *)xcalloc(li->nparents * (uint32_t)sizeof(Pick));
        if (g_oom) return 0;
        uint32_t nextra = 0;
        for (uint32_t pi = 0; pi < li->nparents; pi++) {
            if (gens[pi].ncl > 1) nextra += gens[pi].ncl - 1u;
        }
        Extra *extras = (Extra *)xalloc((nextra ? nextra : 1u) * (uint32_t)sizeof(Extra));
        if (g_oom) return 0;
        uint32_t ne = 0;
        for (uint32_t pi = 0; pi < li->nparents; pi++) {
            ParentGen *g = &gens[pi];
            Cluster *copy = (Cluster *)xalloc(g->ncl * (uint32_t)sizeof(Cluster));
            if (g_oom) return 0;
            memcpy(copy, g->clusters, g->ncl * (uint32_t)sizeof(Cluster));
            sort_cluster_ptrs(copy, g->ncl);
            Pick *pk = &picks[pi];
            pk->items = (Cluster **)xalloc(g->ncl * (uint32_t)sizeof(Cluster *));
            if (g_oom) return 0;
            pk->cap = g->ncl;
            pk->items[pk->count++] = &copy[0];
            for (uint32_t k = 1; k < g->ncl; k++) {
                extras[ne].p_index = pi;
                extras[ne].first_member = copy[k].members[0];
                extras[ne].confidence = copy[k].confidence;
                extras[ne].cluster = &copy[k];
                ne++;
            }
        }
        /* stable insertion sort extras by (-confidence, p_index, first_member) */
        for (uint32_t i = 1; i < ne; i++) {
            Extra tmp = extras[i];
            uint32_t j = i;
            while (j > 0) {
                Extra *prev = &extras[j - 1u];
                int before = 0;
                if (prev->confidence < tmp.confidence) before = 1;
                else if (prev->confidence == tmp.confidence) {
                    if (prev->p_index > tmp.p_index) before = 1;
                    else if (prev->p_index == tmp.p_index && prev->first_member > tmp.first_member) before = 1;
                }
                if (!before) break;
                extras[j] = extras[j - 1u];
                j--;
            }
            extras[j] = tmp;
        }
        int64_t budget = li->quota - (int64_t)li->nparents;
        for (uint32_t ei = 0; ei < ne; ei++) {
            if (budget <= 0) break;
            Pick *pk = &picks[extras[ei].p_index];
            if (pk->count < pk->cap) pk->items[pk->count++] = extras[ei].cluster;
            budget--;
        }
        for (uint32_t pi = 0; pi < li->nparents; pi++) {
            ParentGen *g = &gens[pi];
            Pick *pk = &picks[pi];
            sort_cluster_ptr_array(pk->items, pk->count);
            for (uint32_t k = 0; k < pk->count; k++) {
                Cluster *c = pk->items[k];
                Str description = join_clauses(g, c->members, c->nm);
                Str reason = build_reason(c->members, c->nm, c->confidence);
                if (!first_item) buf_putc(&body, ',');
                first_item = 0;
                write_item(&body, g->key, c->title, description, c->crit, c->ncrit, reason);
            }
        }
    }

    buf_puts(out, "{\"schema\":\"split.v1\",\"step\":");
    json_escape(out, li->step);
    buf_puts(out, ",\"items\":[");
    buf_put(out, body.p, body.n);
    buf_puts(out, "]}");
    if (g_oom) return 0;
    return 1;
}

/* ------------------------------------------------------------------ */
/* Exported ABI                                                       */
/* ------------------------------------------------------------------ */

__attribute__((used)) uint32_t alloc(uint32_t len) {
    void *p = xalloc(len);
    if (g_oom) return 0;
    return (uint32_t)(uintptr_t)p;
}

__attribute__((used)) uint64_t generate(uint32_t ptr, uint32_t len) {
    uint64_t available = (uint64_t)mem_bytes();
    if ((uint64_t)ptr + (uint64_t)len > available) return 0;
    Str raw;
    raw.p = (const uint8_t *)(uintptr_t)ptr;
    raw.n = len;
    LayerInput li;
    if (!parse_envelope(raw, &li)) return 0;
    if (g_oom) return 0;
    Buf out;
    buf_init(&out, 256);
    if (!generate_output(&li, &out)) return 0;
    if (g_oom) return 0;
    uint32_t out_addr = (uint32_t)(uintptr_t)out.p;
    uint32_t out_len = out.n;
    return ((uint64_t)out_addr << 32) | (uint64_t)out_len;
}
