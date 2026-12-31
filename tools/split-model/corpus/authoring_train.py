"""Deterministic synthetic corpus generator for train/dev splits.

The generator composes compact Chinese capability clauses from self-authored
topic vocabularies (actions, objects, roles, qualifiers, criteria templates
and background text). The generation plan directly produces the independent
annotations: every clause is emitted with its target-group label (or "bg" for
a distractor), and acceptance clauses are emitted with their owning target
label. No model prediction is involved.

Topics are disjoint by split: train uses project/crm/ecommerce/content/finance/
devops, dev uses manufacturing/hotel, heldout (hand-authored in
authoring_heldout.py) uses logistics/iot/healthcare/analytics.
"""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from corpus import corpus_common as C

SEED = 20261231


class Rng(object):
    """Small deterministic LCG so corpus bytes do not depend on Python RNG."""

    def __init__(self, seed):
        self.state = (seed & 0x7FFFFFFF) or 1

    def next(self):
        self.state = (1103515245 * self.state + 12345) & 0x7FFFFFFF
        return self.state

    def below(self, n):
        return self.next() % n

    def pick(self, items):
        return items[self.below(len(items))]

    def chance(self, num, den=100):
        return self.below(den) < num


def action(name, surfaces):
    return {"id": name, "surfaces": surfaces}


def obj(name, surfaces):
    return {"id": name, "surfaces": surfaces}


TOPICS = {
    "project": {
        "label": "项目协作",
        "actions": [
            action("create", ["创建", "新建", "新增"]),
            action("edit", ["编辑", "修改", "调整"]),
            action("filter", ["筛选", "过滤"]),
            action("export", ["导出"]),
            action("approve", ["审批", "审核"]),
            action("notify", ["通知", "提醒"]),
            action("assign", ["分配", "指派"]),
            action("stats", ["统计", "汇总"]),
            action("archive", ["归档"]),
            action("comment", ["评论", "留言"]),
        ],
        "objects": [
            obj("task", ["任务", "待办"]),
            obj("member", ["成员", "人员"]),
            obj("milestone", ["里程碑"]),
            obj("report", ["报告", "报表"]),
            obj("template", ["模板"]),
            obj("tag", ["标签"]),
            obj("comment", ["评论", "留言"]),
            obj("attachment", ["附件"]),
        ],
        "quals": ["按日期", "按负责人", "按状态", "按标签", "按项目", "按优先级"],
    },
    "crm": {
        "label": "客户管理",
        "actions": [
            action("create", ["创建", "新建", "新增"]),
            action("edit", ["编辑", "修改", "更新"]),
            action("query", ["查询", "搜索", "检索"]),
            action("filter", ["筛选", "过滤"]),
            action("assign", ["分配", "指派"]),
            action("track", ["跟踪", "追踪"]),
            action("notify", ["通知", "提醒"]),
            action("export", ["导出"]),
            action("stats", ["统计", "汇总"]),
        ],
        "objects": [
            obj("customer", ["客户"]),
            obj("lead", ["线索"]),
            obj("contract", ["合同"]),
            obj("quote", ["报价单"]),
            obj("invoice", ["发票"]),
            obj("message", ["消息", "站内信"]),
            obj("tag", ["标签"]),
            obj("report", ["报告", "报表"]),
        ],
        "quals": ["按日期", "按负责人", "按阶段", "按标签", "按客户", "按金额"],
    },
    "ecommerce": {
        "label": "电商交易",
        "actions": [
            action("create", ["创建", "新建"]),
            action("pay", ["支付", "付款"]),
            action("refund", ["退款"]),
            action("export", ["导出"]),
            action("filter", ["筛选", "过滤"]),
            action("notify", ["通知", "推送"]),
            action("validate", ["校验", "核对"]),
            action("stats", ["统计", "汇总"]),
            action("dispatch", ["发货", "配送"]),
        ],
        "objects": [
            obj("order", ["订单"]),
            obj("product", ["商品"]),
            obj("cart", ["购物车"]),
            obj("coupon", ["优惠券"]),
            obj("inventory", ["库存"]),
            obj("bill", ["账单"]),
            obj("package", ["包裹"]),
            obj("customer", ["客户"]),
        ],
        "quals": ["按日期", "按状态", "按商品", "按金额", "按渠道", "按客户"],
    },
    "content": {
        "label": "内容发布",
        "actions": [
            action("create", ["创建", "新建", "撰写"]),
            action("edit", ["编辑", "修改"]),
            action("publish", ["发布"]),
            action("approve", ["审核", "审批"]),
            action("filter", ["筛选", "过滤"]),
            action("comment", ["评论", "留言"]),
            action("share", ["分享", "转发"]),
            action("archive", ["归档"]),
            action("stats", ["统计", "汇总"]),
        ],
        "objects": [
            obj("doc", ["文档", "文章"]),
            obj("attachment", ["附件"]),
            obj("comment", ["评论", "留言"]),
            obj("tag", ["标签"]),
            obj("version", ["版本"]),
            obj("template", ["模板"]),
            obj("knowledge", ["知识库"]),
            obj("feed", ["动态"]),
        ],
        "quals": ["按日期", "按栏目", "按标签", "按作者", "按状态", "按热度"],
    },
    "finance": {
        "label": "财务报销",
        "actions": [
            action("create", ["填写", "录入"]),
            action("approve", ["审批", "审核"]),
            action("pay", ["支付", "付款"]),
            action("export", ["导出"]),
            action("validate", ["校验", "核对"]),
            action("filter", ["筛选", "过滤"]),
            action("stats", ["统计", "汇总"]),
            action("settle", ["结算", "对账"]),
            action("notify", ["通知", "提醒"]),
        ],
        "objects": [
            obj("expense", ["报销单"]),
            obj("invoice", ["发票"]),
            obj("budget", ["预算"]),
            obj("transaction", ["流水", "交易"]),
            obj("account", ["账户"]),
            obj("cost", ["成本", "费用"]),
            obj("approval", ["审批单"]),
            obj("voucher", ["凭证"]),
        ],
        "quals": ["按日期", "按部门", "按项目", "按类型", "按状态", "按金额"],
    },
    "devops": {
        "label": "研发运维",
        "actions": [
            action("create", ["创建", "新建"]),
            action("deploy", ["部署"]),
            action("monitor", ["监控", "监测"]),
            action("alert", ["告警", "预警"]),
            action("filter", ["筛选", "过滤"]),
            action("retry", ["重试"]),
            action("archive", ["归档"]),
            action("validate", ["校验", "检查"]),
            action("stats", ["统计", "汇总"]),
        ],
        "objects": [
            obj("build", ["构建"]),
            obj("artifact", ["制品"]),
            obj("log", ["日志"]),
            obj("metric", ["指标"]),
            obj("alarm", ["告警"]),
            obj("pipeline", ["流水线"]),
            obj("release", ["发布单"]),
            obj("config", ["配置"]),
        ],
        "quals": ["按时间", "按服务", "按环境", "按项目", "按状态", "按级别"],
    },
    "manufacturing": {
        "label": "生产制造",
        "actions": [
            action("create", ["创建", "新建"]),
            action("validate", ["质检", "检验", "检查"]),
            action("assign", ["派工", "分配"]),
            action("filter", ["筛选", "过滤"]),
            action("count", ["盘点", "统计"]),
            action("store", ["入库", "出库"]),
            action("monitor", ["监控", "监测"]),
            action("archive", ["归档"]),
            action("notify", ["通知", "提醒"]),
        ],
        "objects": [
            obj("ticket", ["工单"]),
            obj("material", ["物料"]),
            obj("batch", ["批次"]),
            obj("device", ["设备"]),
            obj("quality", ["质量"]),
            obj("warehouse", ["仓库"]),
            obj("record", ["记录"]),
            obj("plan", ["排产计划", "计划"]),
        ],
        "quals": ["按日期", "按产线", "按批次", "按状态", "按车间", "按物料"],
    },
    "hotel": {
        "label": "酒店预订",
        "actions": [
            action("book", ["预订", "预约"]),
            action("checkin", ["入住"]),
            action("checkout", ["退房"]),
            action("filter", ["筛选", "过滤"]),
            action("assign", ["分配"]),
            action("notify", ["通知", "提醒"]),
            action("refund", ["退款"]),
            action("stats", ["统计", "汇总"]),
            action("edit", ["调整", "修改"]),
        ],
        "objects": [
            obj("room", ["房间"]),
            obj("guest", ["住客", "客人"]),
            obj("order", ["订单"]),
            obj("bill", ["账单"]),
            obj("room_status", ["房态"]),
            obj("coupon", ["优惠券"]),
            obj("report", ["报表", "报告"]),
            obj("contract", ["合同", "协议"]),
        ],
        "quals": ["按日期", "按房型", "按楼层", "按状态", "按渠道", "按客人"],
    },
    "logistics": {
        "label": "物流配送",
        "actions": [
            action("create", ["创建", "新建"]),
            action("dispatch", ["配送", "发货"]),
            action("deliver", ["送达", "投递"]),
            action("track", ["跟踪", "追踪"]),
            action("filter", ["筛选", "过滤"]),
            action("assign", ["分配", "调度"]),
            action("count", ["盘点", "统计"]),
            action("notify", ["通知", "提醒"]),
            action("store", ["入库", "出库"]),
        ],
        "objects": [
            obj("waybill", ["运单"]),
            obj("package", ["包裹"]),
            obj("route", ["路线", "线路"]),
            obj("vehicle", ["车辆"]),
            obj("driver", ["司机"]),
            obj("warehouse", ["仓库"]),
            obj("goods", ["货物"]),
            obj("record", ["记录"]),
        ],
        "quals": ["按日期", "按线路", "按司机", "按仓库", "按状态", "按区域"],
    },
    "iot": {
        "label": "设备监测",
        "actions": [
            action("collect", ["采集", "收集"]),
            action("monitor", ["监控", "监测"]),
            action("alert", ["告警", "预警"]),
            action("control", ["控制"]),
            action("calibrate", ["校准"]),
            action("filter", ["筛选", "过滤"]),
            action("export", ["导出"]),
            action("store", ["存储"]),
            action("assign", ["分配"]),
        ],
        "objects": [
            obj("device", ["设备"]),
            obj("sensor", ["传感器"]),
            obj("metric", ["指标"]),
            obj("alarm", ["告警"]),
            obj("firmware", ["固件"]),
            obj("threshold", ["阈值"]),
            obj("report", ["报表", "报告"]),
            obj("log", ["日志"]),
        ],
        "quals": ["按时间", "按设备", "按区域", "按类型", "按状态", "按级别"],
    },
    "healthcare": {
        "label": "医疗预约",
        "actions": [
            action("book", ["预约", "挂号"]),
            action("diagnose", ["问诊", "接诊"]),
            action("prescribe", ["开方"]),
            action("review", ["复诊", "复核"]),
            action("filter", ["筛选", "过滤"]),
            action("notify", ["通知", "提醒"]),
            action("validate", ["校验", "核对"]),
            action("assign", ["分配"]),
            action("archive", ["归档"]),
        ],
        "objects": [
            obj("patient", ["患者", "病人"]),
            obj("doctor", ["医生"]),
            obj("department", ["科室"]),
            obj("prescription", ["处方"]),
            obj("medical_record", ["病历"]),
            obj("bed", ["床位"]),
            obj("schedule", ["排班"]),
            obj("report", ["报告"]),
        ],
        "quals": ["按日期", "按科室", "按医生", "按状态", "按患者", "按时段"],
    },
    "analytics": {
        "label": "数据看板",
        "actions": [
            action("create", ["创建", "新建"]),
            action("analyze", ["分析"]),
            action("filter", ["筛选", "过滤"]),
            action("export", ["导出"]),
            action("display", ["展示", "显示"]),
            action("subscribe", ["订阅"]),
            action("stats", ["统计", "汇总"]),
            action("notify", ["通知", "提醒", "推送"]),
            action("validate", ["校验", "核对"]),
            action("archive", ["归档"]),
            action("edit", ["编辑", "修改"]),
        ],
        "objects": [
            obj("report", ["报表", "报告"]),
            obj("dashboard", ["看板"]),
            obj("metric", ["指标"]),
            obj("dimension", ["维度"]),
            obj("data", ["数据"]),
            obj("chart", ["图表"]),
            obj("sample", ["样本"]),
            obj("record", ["记录"]),
        ],
        "quals": ["按日期", "按区域", "按渠道", "按维度", "按状态", "按项目"],
    },
}

BACKGROUNDS = [
    "背景：当前业务依赖手工方式处理，效率较低。",
    "本需求旨在提升整体协作效率与处理体验。",
    "为了统一管理流程，需要对现有能力进行梳理。",
    "目标：降低人工操作成本，提高处理效率。",
    "说明：本次建设不涉及历史数据迁移。",
    "系统需兼容现有数据格式，保持接口稳定。",
    "注意：范围外的个性化配置不在本次考虑。",
    "当前现状是信息分散在多个表格中，难以统一追踪。",
    "同时希望改善跨团队协作体验与满意度。",
    "本史诗聚焦核心流程，整体目标保持不变。",
    "备注：实施期间不影响现有业务运行。",
    "整体规划分为多个阶段，本次只覆盖基础能力。",
]

ROLES = ["用户", "管理员", "成员", "运营人员"]


def build_capabilities(topic_key):
    topic = TOPICS[topic_key]
    caps = []
    for ai, act in enumerate(topic["actions"]):
        for oi, ob in enumerate(topic["objects"]):
            if (ai + oi) % 3 == 0 or ai == 1:
                caps.append((act, ob))
    # Ensure deterministic non-empty list.
    return caps


def clause_text(rng, act, ob, qual, variant):
    a = act["surfaces"][variant % len(act["surfaces"])]
    o = ob["surfaces"][variant % len(ob["surfaces"])]
    role = rng.pick(ROLES)
    templates = [
        "支持%s%s%s" % (qual, a, o),
        "%s可%s%s%s" % (role, qual, a, o),
        "支持%s%s" % (a, o),
        "提供%s%s能力" % (a, o),
        "需要支持%s%s" % (a, o),
        "支持%s%s%s并展示处理结果" % (qual, a, o),
        "%s可以%s%s" % (role, a, o),
    ]
    return templates[variant % len(templates)]


NEAR_ACTION_SURFACES = {
    # General near-synonym wording used by paraphrase clauses. The canonical
    # action may differ from the first clause; the shared object still links
    # the pair, which teaches the pair head to tolerate wording variation.
    "stats": [("analyze", "分析")],
    "analyze": [("stats", "统计")],
    "query": [("filter", "筛选")],
    "filter": [("query", "查询")],
}

PARAPHRASE_QUALS = ["按日期", "按状态", "按负责人", "按类型", "按项目"]


def paraphrase_clause(rng, act, ob, qual, variant):
    a = act["surfaces"][(variant + 1) % len(act["surfaces"])]
    o = ob["surfaces"][(variant + 1) % len(ob["surfaces"])]
    if rng.chance(35) and act["id"] in NEAR_ACTION_SURFACES:
        a = rng.pick(NEAR_ACTION_SURFACES[act["id"]])[1]
    if rng.chance(40):
        qual = rng.pick(PARAPHRASE_QUALS)
    extra = ""
    if rng.chance(30):
        extra = rng.pick(["并自动发送通知", "并记录操作日志", "并展示处理结果", "并校验数据"])
    templates = [
        "可%s%s%s%s" % (qual, a, o, extra),
        "支持%s%s%s%s" % (qual, a, o, extra),
        "%s可通过菜单%s%s%s" % (rng.pick(ROLES), a, o, extra),
        "提供%s%s%s%s能力" % (qual, a, o, extra),
        "%s支持%s%s%s%s" % (rng.pick(ROLES), qual, a, o, extra),
        "%s可%s%s%s%s" % (rng.pick(ROLES), qual, a, o, extra),
    ]
    return templates[variant % len(templates)]


def criterion_text(rng, act, ob):
    a = act["surfaces"][rng.below(len(act["surfaces"]))]
    o = ob["surfaces"][rng.below(len(ob["surfaces"]))]
    templates = [
        "%s%s后结果实时刷新" % (a, o),
        "重复%s%s不会产生重复数据" % (a, o),
        "未授权用户无法%s%s" % (a, o),
        "每次%s%s均记录操作日志" % (a, o),
        "%s变更后%s页面同步更新" % (o, a),
        "%s%s操作失败时给出明确提示" % (a, o),
    ]
    return templates[rng.below(len(templates))]


def gen_parent_blocks(rng, step, caps, target_count, level, force_bullet=None):
    """Create rendered blocks + target metadata for one parent."""
    chosen = []
    # deterministic target selection by step offset
    base = rng.below(len(caps))
    first = caps[base]
    for k in range(target_count):
        if k > 0 and rng.chance(40):
            # Hard negative: share only the action or only the object with the
            # first target so the pair model must use combined evidence.
            same_action = [c for c in caps if c[0]["id"] == first[0]["id"]
                           and c[1]["id"] != first[1]["id"] and c not in chosen]
            same_object = [c for c in caps if c[1]["id"] == first[1]["id"]
                           and c[0]["id"] != first[0]["id"] and c not in chosen]
            pool = same_action if (k % 2 == 1 and same_action) else (same_object or same_action)
            if pool:
                chosen.append(rng.pick(pool))
                continue
        chosen.append(caps[(base + k * 3) % len(caps)])

    clause_plan = []  # (label, text)
    # background before
    if level == "distractor" or rng.chance(45):
        clause_plan.append(("bg", BACKGROUNDS[rng.below(len(BACKGROUNDS))]))
    for idx, (act, ob) in enumerate(chosen):
        label = "t%d" % (idx + 1)
        qual = rng.pick(["按日期", "按状态", "按标签", "按负责人", "按项目", "按优先级", "按类型"])
        first = clause_text(rng, act, ob, qual, rng.below(7))
        clause_plan.append((label, first))
        extra = 0
        if idx == 0 and level in ("paraphrase", "quota"):
            extra = 1 + rng.below(2)
        elif idx > 0 and level == "quota":
            extra = 0
        elif rng.chance(25):
            extra = 1
        for e in range(extra):
            clause_plan.append((label, paraphrase_clause(rng, act, ob, qual, e + rng.below(5))))
    if level == "distractor" or rng.chance(45):
        clause_plan.append(("bg", BACKGROUNDS[rng.below(len(BACKGROUNDS))]))

    bullet = force_bullet if force_bullet is not None else rng.chance(40)
    blocks = []
    if bullet:
        blocks.append(("b", clause_plan))
    else:
        # Sometimes split background overview into its own paragraph.
        if len(clause_plan) > 2 and clause_plan[0][0] == "bg" and rng.chance(50):
            blocks.append(("p", [clause_plan[0]]))
            rest = clause_plan[1:]
            if rest and rest[-1][0] == "bg" and rng.chance(50):
                blocks.append(("p", rest[:-1]))
                blocks.append(("p", [rest[-1]]))
            else:
                blocks.append(("p", rest))
        else:
            blocks.append(("p", clause_plan))

    criteria = []
    for idx, (act, ob) in enumerate(chosen):
        if rng.chance(55):
            criteria.append(("t%d" % (idx + 1), criterion_text(rng, act, ob)))

    return blocks, criteria, chosen


def make_story_title(rng, caps, topic_label):
    act, ob = caps[0]
    return "%s%s能力" % (topic_label, ob["surfaces"][0])


def generate_split(step, topic_key, sample_idx, level):
    topic = TOPICS[topic_key]
    rng = Rng(SEED + sample_idx * 7919 + {"epic": 13, "story": 29, "issue": 47}[step])
    caps = build_capabilities(topic_key)
    sid = "%s-%s-%02d" % (step, topic_key, sample_idx)

    if step == "issue":
        target_count = 1
        blocks, criteria, chosen = gen_parent_blocks(rng, step, caps, target_count, level)
        title = make_story_title(rng, chosen, topic["label"])
        p = C.parent("st1", "story", title, blocks, criteria=criteria)
        source = {"kind": "requirement", "title": "需求：%s能力建设" % topic["label"],
                  "description": "为了提升业务效率，需要建设%s相关能力。" % topic["label"],
                  "criteria": ["功能上线后通过验收"]}
        return C.sample(sid, step, topic_key, level, [p], remaining_quota=100, source=source)

    if step == "epic":
        parent_kind = "requirement"
        default_key = "$source"
        second_key = "$source"
    elif step == "story":
        parent_kind = "epic"
        default_key = "ep1"
        second_key = "ep2"
    else:
        parent_kind = "story"
        default_key = "st1"
        second_key = "st2"

    multi_parent = step != "epic" and (level == "multi_parent" or (sample_idx % 11 == 10))
    if step == "epic" and level == "multi_parent":
        level = "multi"
    quota = 100

    if multi_parent:
        blocks1, crit1, chosen1 = gen_parent_blocks(rng, step, caps, 1, "single")
        blocks2, crit2, chosen2 = gen_parent_blocks(rng, step, caps, 2, "multi")
        parents = [
            C.parent(default_key, parent_kind, "%s能力（一）" % topic["label"], blocks1, criteria=crit1),
            C.parent(second_key, parent_kind, "%s能力（二）" % topic["label"],
                     blocks2, criteria=crit2),
        ]
        source = {"kind": "requirement", "title": "需求：%s能力建设" % topic["label"],
                  "description": "为了提升业务效率，需要建设%s相关能力。" % topic["label"],
                  "criteria": ["功能上线后通过验收"]}
        return C.sample(sid, step, topic_key, level, parents, remaining_quota=quota, source=source)

    target_count = 1 if level == "single" else (3 if level == "multi3" else 2)
    if level == "quota":
        target_count = 2
        quota = 1
    blocks, criteria, chosen = gen_parent_blocks(rng, step, caps, target_count, level)
    if level == "quota":
        # Ensure the first target is the stronger one (has paraphrase clauses)
        # and carries quota_expected_targets. The generator guarantees t1 was
        # emitted with an extra paraphrase clause because level passed to
        # gen_parent_blocks uses "quota" -> handle explicitly below.
        pass
    parent_key = default_key
    title = make_story_title(rng, chosen, topic["label"])
    expected = ["t1"] if level == "quota" else None
    p = C.parent(parent_key, parent_kind, title, blocks, criteria=criteria,
                 quota_expected_targets=expected)
    source = {"kind": "requirement", "title": "需求：%s能力建设" % topic["label"],
              "description": "为了提升业务效率，需要建设%s相关能力。" % topic["label"],
              "criteria": ["功能上线后通过验收"]}
    return C.sample(sid, step, topic_key, level, [p], remaining_quota=quota, source=source)


def build_train_dev():
    train_topics = ["project", "crm", "ecommerce", "content", "finance", "devops"]
    dev_topics = ["manufacturing", "hotel"]
    train_levels = ["single", "multi", "paraphrase", "multi", "distractor", "multi3", "quota", "paraphrase"]
    dev_levels = ["single", "multi", "paraphrase", "distractor", "multi3", "multi_parent", "quota", "multi"]

    train = []
    for step in ("epic", "story", "issue"):
        for i in range(24):
            topic = train_topics[i % len(train_topics)]
            level = train_levels[i % len(train_levels)]
            train.append(C.build_sample(generate_split(step, topic, i + 1, level)))
    dev = []
    for step in ("epic", "story", "issue"):
        for i in range(8):
            topic = dev_topics[i % len(dev_topics)]
            level = dev_levels[i % len(dev_levels)]
            dev.append(C.build_sample(generate_split(step, topic, i + 1, level)))
    return train, dev


def main():
    out_dir = os.path.dirname(os.path.abspath(__file__))
    train, dev = build_train_dev()
    ids_train = C.write_jsonl(os.path.join(out_dir, "train.jsonl"), train)
    ids_dev = C.write_jsonl(os.path.join(out_dir, "dev.jsonl"), dev)
    print("train=%d dev=%d" % (len(ids_train), len(ids_dev)))


if __name__ == "__main__":
    main()
