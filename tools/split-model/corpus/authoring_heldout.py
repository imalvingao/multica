"""Hand-authored held-out corpus split by business topic.

Every clause and criterion is written by hand together with its grouping
label (``bg`` for distractor/background text, ``t1``/``t2``/``t3`` for target
groups).  Labels are assigned by the author before any model is run.  The
held-out topics (logistics, iot, healthcare, analytics) never appear in the
training or dev splits, and no sentence template is shared with
``authoring_train.py``.

Each step (epic, story, issue) contains ten grouping samples covering
single-target, multi-target, paraphrase, distractor, bullet-list, quota and
multi-parent cases, plus one insufficient-input refusal sample.
"""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import corpus_common as C


def _src(title, blocks, criteria=None):
    """Build a standalone requirement source for epic-step samples."""
    pub, _ = C._render_parent(C.parent("$source", "requirement", title, blocks, criteria))
    return pub


def _p(*items):
    return ("p", list(items))


def _b(*items):
    return ("b", list(items))


EPIC_SAMPLES = [
    C.sample(
        "epic-h01", "epic", "logistics", "single_paraphrase",
        parents=[C.parent("$source", "requirement", "运单跟踪需求", [
            _p(("bg", "背景：客户希望随时了解包裹配送进度"),
               ("t1", "支持按运单号查询包裹当前的配送状态"),
               ("t1", "可按运单号检索运单的实时轨迹信息"),
               ("t1", "查询结果需要展示最新签收记录")),
        ], criteria=[
            ("t1", "输入不存在的运单号时提示无记录"),
            ("t1", "查询结果按时间倒序展示"),
        ])],
    ),
    C.sample(
        "epic-h02", "epic", "logistics", "multi_target",
        parents=[C.parent("$source", "requirement", "仓储出入库与车辆调度需求", [
            _p(("t1", "支持仓库管理员办理货物入库并记录批次信息"),
               ("t1", "货物出库时需要校验批次与数量"),
               ("t2", "支持按线路分配车辆和司机"),
               ("t2", "可调度司机执行当日配送任务")),
        ], criteria=[
            ("t1", "入库记录保存后立即可查"),
            ("t2", "分配车辆后通知司机"),
        ])],
    ),
    C.sample(
        "epic-h03", "epic", "iot", "multi_target_three_distractor_paraphrase",
        parents=[C.parent("$source", "requirement", "设备监测告警需求", [
            _p(("bg", "本需求旨在提升设备运行监测效率"),
               ("t1", "支持按区域采集传感器指标数据"),
               ("t1", "可按设备类型收集传感器上报的指标"),
               ("t2", "当指标超过阈值时自动触发告警"),
               ("t2", "支持按级别筛选告警记录"),
               ("t3", "支持远程下发固件升级任务"),
               ("t3", "固件升级完成后重启设备")),
        ], criteria=[
            ("t2", "告警产生后通知值班人员"),
            ("t3", "升级失败时恢复原有固件版本"),
        ])],
    ),
    C.sample(
        "epic-h04", "epic", "healthcare", "distractor_embedded_paraphrase",
        parents=[C.parent("$source", "requirement", "预约挂号需求", [
            _p(("t1", "支持患者按科室预约挂号"),
               ("t2", "支持按日期和医生筛选号源"),
               ("bg", "说明：本次不涉及医保结算接口改造"),
               ("t2", "可按医生排班过滤可预约时段"),
               ("t1", "预约成功后向患者发送通知")),
        ], criteria=[
            ("t1", "预约成功后向患者发送通知"),
            ("t2", "筛选结果按日期升序排列"),
        ])],
        notes="criterion t1 is a repeat of a description clause on purpose to check dedupe",
    ),
    C.sample(
        "epic-h05", "epic", "analytics", "single_target_criteria",
        parents=[C.parent("$source", "requirement", "报表导出需求", [
            _p(("bg", "目前运营团队需要定期整理数据报表"),
               ("t1", "支持在报表页面按日期筛选数据"),
               ("t1", "筛选后的数据可以导出为表格文件"),
               ("t1", "导出任务完成后发送提醒")),
        ], criteria=[
            ("t1", "导出文件只包含筛选日期范围内的数据"),
            ("t1", "未授权成员无法导出报表数据"),
        ])],
    ),
    C.sample(
        "epic-h06", "epic", "logistics", "quota_alloc",
        remaining_quota=1,
        parents=[C.parent("$source", "requirement", "车辆调度与签收需求", [
            _p(("t1", "支持按线路分配车辆和司机"),
               ("t1", "可按线路调度车辆执行配送任务"),
               ("t1", "分配完成后通知司机接收任务"),
               ("t2", "支持导出报表")),
        ], criteria=[
            ("t1", "车辆分配后司机收到任务通知"),
        ], quota_expected_targets=["t1"])],
    ),
    C.sample(
        "epic-h07", "epic", "iot", "bullet_multi_paraphrase",
        parents=[C.parent("$source", "requirement", "设备远程运维需求", [
            _b(("t1", "支持批量下发设备配置"),
               ("t2", "实时监测传感器指标变化"),
               ("t1", "可批量下发配置到指定设备"),
               ("t2", "指标异常时触发告警通知")),
        ])],
    ),
    C.sample(
        "epic-h08", "epic", "analytics", "multi_shared_vocab",
        parents=[C.parent("$source", "requirement", "看板权限与分析需求", [
            _p(("t1", "支持管理员为成员分配看板权限"),
               ("t2", "支持按区域分析销售数据指标"),
               ("t1", "可邀请成员并授予看板查看权限"),
               ("t2", "可按维度统计各区域指标数据")),
        ], criteria=[
            ("t1", "成员未授权时无法查看看板"),
            ("t2", "指标数据按维度汇总展示"),
        ])],
    ),
    C.sample(
        "epic-h10", "epic", "healthcare", "short_single_paraphrase",
        parents=[C.parent("$source", "requirement", "复诊提醒需求", [
            _p(("t1", "支持向患者发送复诊提醒"),
               ("t1", "可按预约时间提醒患者复诊")),
        ], criteria=[
            ("t1", "提醒发送后记录通知时间"),
        ])],
    ),
    C.sample(
        "epic-h11", "epic", "analytics", "multi_target",
        parents=[C.parent("$source", "requirement", "订阅推送需求", [
            _p(("t1", "支持按日期生成分析报告"),
               ("t2", "支持订阅看板并按时段推送"),
               ("t1", "可生成指定日期的数据报表"),
               ("t2", "可按渠道订阅指标周报")),
        ], criteria=[
            ("t1", "生成报告后自动发送给管理员"),
            ("t2", "订阅看板后新数据推送提醒"),
        ])],
    ),
    C.sample(
        "epic-h09", "epic", "logistics", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("$source", "requirement", "物流信息整合需求", [
            _p(("bg", "背景：当前物流信息分散在多个系统中")),
        ])],
    ),
]

STORY_SAMPLES = [
    C.sample(
        "story-h01", "story", "logistics", "single",
        source=_src("运单跟踪", [_p(("t1", "支持按运单号查询包裹配送状态"))]),
        parents=[C.parent("ep1", "epic", "运单查询", [
            _p(("bg", "背景：客户需要随时掌握包裹配送进度"),
               ("t1", "支持按运单号查询包裹配送状态"),
               ("t1", "可检索运单的实时配送轨迹")),
        ], criteria=[
            ("t1", "输入无效运单号时返回错误提示"),
        ])],
    ),
    C.sample(
        "story-h02", "story", "logistics", "multi_target",
        parents=[C.parent("ep1", "epic", "仓储作业与车辆调度", [
            _p(("t1", "支持仓库管理员办理货物入库"),
               ("t1", "出库时校验货物批次和数量"),
               ("t2", "支持按路线分配配送车辆"),
               ("t2", "调度司机执行配送任务")),
        ], criteria=[
            ("t1", "入库货物批次缺省时禁止保存"),
            ("t2", "车辆分配后通知司机接单"),
        ])],
    ),
    C.sample(
        "story-h03", "story", "iot", "paraphrase_distractor",
        parents=[C.parent("ep1", "epic", "设备监测告警", [
            _p(("bg", "本史诗旨在提升设备监测效率"),
               ("t1", "支持按区域采集传感器指标"),
               ("t1", "可收集各区域传感器的监测指标"),
               ("bg", "说明：本次不涉及硬件固件更换"),
               ("t2", "指标超过阈值时触发告警"),
               ("t2", "告警级别按阈值自动判定")),
        ], criteria=[
            ("t1", "采集指标数据需去重后存储"),
            ("t2", "阈值告警产生后立即通知值班人员"),
        ])],
    ),
    C.sample(
        "story-h04", "story", "healthcare", "multi_three_bullet",
        parents=[C.parent("ep1", "epic", "预约与排班管理", [
            _b(("t1", "支持患者按科室预约挂号"),
               ("t2", "支持按日期筛选医生排班"),
               ("t3", "支持医生为患者开具处方"),
               ("t1", "可按医生号源预约就诊时段"),
               ("t2", "可按科室过滤可用排班"),
               ("t3", "处方需要校验患者过敏信息")),
        ], criteria=[
            ("t3", "开具处方后同步记录到病历"),
            ("t1", "预约成功后通知患者"),
            ("t2", "筛选结果只显示当天的排班"),
        ])],
    ),
    C.sample(
        "story-h05", "story", "iot", "quota_alloc",
        remaining_quota=1,
        parents=[C.parent("ep1", "epic", "设备运维与告警", [
            _p(("t1", "支持按区域采集传感器指标数据"),
               ("t1", "可按设备类型收集传感器监测指标"),
               ("t1", "采集完成后存储指标数据"),
               ("t2", "支持导出告警报表")),
        ], criteria=[
            ("t1", "采集指标数据保存后可用于分析"),
        ], quota_expected_targets=["t1"])],
    ),
    C.sample(
        "story-h06", "story", "logistics", "multi_parent",
        source=_src("物流查询与仓储", [_p(("t1", "支持物流查询与仓储作业"))]),
        parents=[
            C.parent("ep1", "epic", "运单查询", [
                _p(("t1", "支持按运单号查询包裹状态"),
                   ("t1", "可检索包裹实时物流轨迹")),
            ], criteria=[
                ("t1", "查询不到运单时提示无记录"),
            ]),
            C.parent("ep2", "epic", "仓库出入库", [
                _p(("t1", "支持办理货物入库登记"),
                   ("t1", "出库时核对货物数量"),
                   ("t2", "支持按批次盘点仓库货物")),
            ], criteria=[
                ("t1", "入库货物信息保存后立即可查"),
                ("t2", "盘点结果生成差异报告"),
            ]),
        ],
    ),
    C.sample(
        "story-h07", "story", "analytics", "distractor",
        parents=[C.parent("ep1", "epic", "数据看板订阅", [
            _p(("bg", "目标：提升运营团队的数据查看效率"),
               ("t1", "支持按维度分析指标数据"),
               ("bg", "系统需兼容现有报表接口"),
               ("t1", "可按区域统计数据指标")),
        ], criteria=[
            ("t1", "分析结果按维度展示图表"),
        ])],
    ),
    C.sample(
        "story-h08", "story", "healthcare", "single_paraphrase",
        parents=[C.parent("ep1", "epic", "患者复诊通知", [
            _p(("t1", "支持按预约时间向患者发送复诊提醒"),
               ("t1", "可提醒患者按时复诊")),
        ], criteria=[
            ("t1", "提醒发送后记录通知时间"),
        ])],
    ),
    C.sample(
        "story-h09", "story", "analytics", "multi_shared_vocab",
        parents=[C.parent("ep1", "epic", "看板权限与协作", [
            _p(("t1", "支持管理员给成员分配看板权限"),
               ("t2", "支持按区域分析销售数据指标"),
               ("t1", "可邀请成员授予看板查看权限"),
               ("t2", "可按区域统计指标数据")),
        ], criteria=[
            ("t1", "成员未授权时无法查看看板"),
            ("t2", "指标数据按维度汇总展示"),
        ])],
    ),
    C.sample(
        "story-h10", "story", "logistics", "bullet_multi",
        parents=[C.parent("ep1", "epic", "物流调度与通知", [
            _b(("t1", "支持按路线分配配送车辆"),
               ("t2", "支持向司机发送任务通知"),
               ("t1", "可调度车辆执行当日配送"),
               ("t2", "任务变更时提醒司机")),
        ], criteria=[
            ("t1", "配送车辆分配后立即生效"),
            ("t2", "每次发送任务通知均记录日志"),
        ])],
    ),
    C.sample(
        "story-h11", "story", "healthcare", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("ep1", "epic", "流程优化思考", [
            _p(("bg", "背景：当前业务尚在规划中")),
        ])],
    ),
]

ISSUE_SAMPLES = [
    C.sample(
        "issue-h01", "issue", "logistics", "merged_issue_with_criteria",
        source=_src("运单跟踪", [_p(("t1", "支持按运单号查询包裹状态"))]),
        parents=[C.parent("st1", "story", "按运单号查询包裹状态", [
            _p(("bg", "背景：客服需要快速答复客户的物流咨询"),
               ("t1", "支持按运单号查询包裹配送状态"),
               ("t1", "查询结果展示最新签收记录")),
        ], criteria=[
            ("t1", "输入不存在的运单号时提示无记录"),
            ("t1", "查询结果按时间倒序展示"),
        ])],
    ),
    C.sample(
        "issue-h02", "issue", "iot", "merged_multi_clause_distractor",
        parents=[C.parent("st1", "story", "设备指标采集与告警", [
            _p(("t1", "支持按区域采集传感器指标数据"),
               ("t1", "指标超过阈值时触发告警通知"),
               ("bg", "说明：本次不涉及固件升级")),
        ], criteria=[
            ("t1", "采集指标数据保存后可用于分析"),
            ("t1", "告警产生后通知值班人员"),
        ])],
    ),
    C.sample(
        "issue-h03", "issue", "healthcare", "merged_paraphrase",
        parents=[C.parent("st1", "story", "患者预约挂号", [
            _p(("t1", "支持患者按科室预约挂号"),
               ("t1", "可按医生排班筛选可预约时段")),
        ], criteria=[
            ("t1", "预约成功后向患者发送通知"),
        ])],
    ),
    C.sample(
        "issue-h04", "issue", "analytics", "merged_issue_with_criteria",
        parents=[C.parent("st1", "story", "报表筛选与导出", [
            _p(("bg", "当前运营团队需要每日整理销售报表"),
               ("t1", "支持在报表页面按日期筛选数据"),
               ("t1", "筛选后的数据可导出为表格文件")),
        ], criteria=[
            ("t1", "导出文件只包含筛选日期范围内的数据"),
            ("t1", "未授权成员无法导出报表数据"),
        ])],
    ),
    C.sample(
        "issue-h05", "issue", "logistics", "merged_bullet",
        parents=[C.parent("st1", "story", "车辆调度与司机通知", [
            _b(("t1", "支持按路线分配配送车辆"),
               ("t1", "分配完成后向司机发送任务通知"),
               ("t1", "支持按车辆查看当日配送进度")),
        ], criteria=[
            ("t1", "车辆分配后司机收到任务通知"),
        ])],
    ),
    C.sample(
        "issue-h06", "issue", "iot", "merged_issue_with_criteria",
        parents=[C.parent("st1", "story", "固件升级任务", [
            _p(("t1", "支持远程下发固件升级任务"),
               ("t1", "升级完成后重启设备并记录版本")),
        ], criteria=[
            ("t1", "升级失败时恢复原有固件版本"),
        ])],
    ),
    C.sample(
        "issue-h07", "issue", "analytics", "merged_issue_with_criteria",
        parents=[C.parent("st1", "story", "指标订阅推送", [
            _p(("t1", "支持按日期生成分析报告"),
               ("t1", "支持订阅看板指标并按周推送")),
        ], criteria=[
            ("t1", "生成报告后自动发送给管理员"),
        ])],
    ),
    C.sample(
        "issue-h08", "issue", "healthcare", "merged_paraphrase",
        parents=[C.parent("st1", "story", "复诊提醒发送", [
            _p(("t1", "支持按预约时间向患者发送复诊提醒"),
               ("t1", "患者可回复确认复诊安排")),
        ], criteria=[
            ("t1", "提醒发送后记录通知时间"),
        ])],
    ),
    C.sample(
        "issue-h09", "issue", "logistics", "merged_distractor",
        parents=[C.parent("st1", "story", "仓库入库与出库校验", [
            _p(("t1", "支持仓库管理员办理货物入库登记"),
               ("t1", "出库时校验货物批次和数量"),
               ("bg", "系统需兼容现有仓储数据格式")),
        ], criteria=[
            ("t1", "入库货物批次缺省时禁止保存"),
        ])],
    ),
    C.sample(
        "issue-h10", "issue", "iot", "multi_parent_merged",
        source=_src("运单与设备告警", [_p(("t1", "支持物流查询与设备告警"))]),
        parents=[
            C.parent("st1", "story", "运单查询", [
                _p(("t1", "支持按运单号查询包裹状态"),
                   ("t1", "查询结果展示最新签收记录")),
            ], criteria=[
                ("t1", "查询不到运单时提示无记录"),
            ]),
            C.parent("st2", "story", "设备告警", [
                _p(("t1", "指标超过阈值时触发告警"),
                   ("t1", "告警产生后通知值班人员")),
            ], criteria=[
                ("t1", "告警级别按阈值自动判定"),
            ]),
        ],
    ),
    C.sample(
        "issue-h11", "issue", "analytics", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("st1", "story", "流程优化思考", [
            _p(("bg", "背景：当前流程仍在规划阶段")),
        ])],
    ),
]

ALL_SAMPLES = EPIC_SAMPLES + STORY_SAMPLES + ISSUE_SAMPLES


def records():
    return [C.build_sample(spec) for spec in ALL_SAMPLES]


def main():
    base = os.path.dirname(os.path.abspath(__file__))
    out = os.path.join(base, "heldout.jsonl")
    recs = records()
    ids = C.write_jsonl(out, recs)
    print("heldout=%d path=%s" % (len(ids), out))


if __name__ == "__main__":
    main()
