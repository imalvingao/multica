"""Hand-authored independent unseen held-out corpus.

This split was authored after the reference model, feature table, thresholds
and evaluation rules were frozen. It uses four business topics that never
appear in train, dev or the original held-out split: education, agriculture,
energy and public_services. Every clause, criterion and label is written by
hand; no model output was consulted while authoring or labelling.

Each step (epic, story, issue) contains ten grouping samples covering
single-target, multi-target, paraphrase and distractor cases, plus one
insufficient-input refusal sample.
"""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import corpus_common as C


def _src(title, blocks, criteria=None):
    pub, _ = C._render_parent(C.parent("$source", "requirement", title, blocks, criteria))
    return pub


def _p(*items):
    return ("p", list(items))


def _b(*items):
    return ("b", list(items))


EPIC_SAMPLES = [
    C.sample(
        "epic-u01", "epic", "education", "single_paraphrase",
        parents=[C.parent("$source", "requirement", "选课报名管理", [
            _p(("bg", "背景:每学期选课期间教务人员需要处理大量报名请求"),
               ("t1", "支持学生按课程名称查询可选课程"),
               ("t1", "可按课程编号检索本学期开设课程"),
               ("t1", "查询结果展示课程剩余名额与上课时间")),
        ], criteria=[
            ("t1", "查询结果只返回状态为开放的课程"),
        ])],
    ),
    C.sample(
        "epic-u02", "epic", "education", "multi_target",
        parents=[C.parent("$source", "requirement", "在线考试与成绩管理", [
            _p(("t1", "支持教师创建考试并设置考试时间"),
               ("t1", "考试开始前可调整试题顺序和分值"),
               ("t2", "支持学生提交答卷并自动保存草稿"),
               ("t2", "提交后的答卷由教师评分并登记成绩")),
        ], criteria=[
            ("t1", "考试时间结束后禁止学生进入考场"),
            ("t2", "成绩发布后学生可查看得分"),
        ])],
    ),
    C.sample(
        "epic-u03", "epic", "agriculture", "multi_target_three_distractor_paraphrase",
        parents=[C.parent("$source", "requirement", "农田种植计划与采收管理", [
            _p(("bg", "目标:提升种植计划执行效率"),
               ("t1", "支持按地块制定种植计划并记录作物品种"),
               ("t1", "可按季节排期安排播种与施肥任务"),
               ("bg", "说明:本次不涉及农机采购流程"),
               ("t2", "支持采集作物生长指标并上报异常"),
               ("t2", "可按区域汇总各作物生长指标")),
        ], criteria=[
            ("t1", "种植计划保存后同步到负责人"),
            ("t2", "指标异常时触发通知"),
        ])],
    ),
    C.sample(
        "epic-u04", "epic", "energy", "distractor_embedded_paraphrase",
        parents=[C.parent("$source", "requirement", "用电监测与费用管理", [
            _p(("t1", "支持采集各区域用电设备运行指标"),
               ("t2", "支持按账单周期统计用电费用"),
               ("bg", "说明:本次不涉及电表硬件更换"),
               ("t2", "可按部门汇总当期用电支出"),
               ("t1", "可按设备类型收集设备运行数据")),
        ], criteria=[
            ("t1", "采集数据缺失时标记异常"),
            ("t2", "费用报表按月生成"),
        ])],
    ),
    C.sample(
        "epic-u05", "epic", "public_services", "single_target_criteria",
        parents=[C.parent("$source", "requirement", "政务事项网上申报", [
            _p(("bg", "目前群众办理事项需要到窗口提交材料"),
               ("t1", "支持申请人在线填写事项申请表单"),
               ("t1", "可上传申请材料并校验材料完整性"),
               ("t1", "提交成功后生成受理编号并发送通知")),
        ], criteria=[
            ("t1", "材料缺失时提示需补充的具体材料"),
            ("t1", "受理编号提交后不可修改"),
        ])],
    ),
    C.sample(
        "epic-u06", "epic", "education", "quota_alloc",
        remaining_quota=1,
        parents=[C.parent("$source", "requirement", "课程评价与成绩查询", [
            _p(("t1", "支持学生按课程查询成绩"),
               ("t1", "可按学期检索已修课程成绩"),
               ("t1", "成绩查询结果展示课程学分"),
               ("t2", "支持教师导出成绩报表")),
        ], criteria=[
            ("t1", "未登录学生无法查询成绩"),
        ], quota_expected_targets=["t1"])],
    ),
    C.sample(
        "epic-u07", "epic", "agriculture", "bullet_multi_paraphrase",
        parents=[C.parent("$source", "requirement", "农产品仓储与质检", [
            _b(("t1", "支持仓库管理员办理农产品入库登记"),
               ("t2", "支持按批次抽查农产品质量"),
               ("t1", "入库时需要核对批次和数量"),
               ("t2", "质检结果按批次登记并上报")),
        ], criteria=[
            ("t1", "入库记录保存后可查询"),
            ("t2", "质检不合格批次禁止出库"),
        ])],
    ),
    C.sample(
        "epic-u08", "epic", "energy", "multi_shared_vocab",
        parents=[C.parent("$source", "requirement", "设备运维与告警处置", [
            _p(("t1", "支持按区域监测发电设备运行状态"),
               ("t2", "支持按级别筛选设备告警记录"),
               ("t1", "可监控各区域设备运行指标"),
               ("t2", "可按时间过滤历史告警")),
        ], criteria=[
            ("t1", "监测指标超过阈值时触发告警"),
            ("t2", "告警记录按时间倒序展示"),
        ])],
    ),
    C.sample(
        "epic-u10", "epic", "public_services", "short_single_paraphrase",
        parents=[C.parent("$source", "requirement", "办事进度通知", [
            _p(("t1", "支持向申请人发送事项办理进度通知"),
               ("t1", "事项审批完成后提醒申请人领取结果")),
        ], criteria=[
            ("t1", "每次发送通知记录发送时间"),
        ])],
    ),
    C.sample(
        "epic-u11", "epic", "agriculture", "multi_target",
        parents=[C.parent("$source", "requirement", "灌溉计划与物资管理", [
            _p(("t1", "支持按地块生成灌溉计划"),
               ("t2", "支持管理农资库存并登记出入库"),
               ("t1", "可按天气调整灌溉排期"),
               ("t2", "农资库存低于阈值时提醒采购")),
        ], criteria=[
            ("t1", "灌溉计划保存后通知负责人"),
            ("t2", "库存盘点结果生成差异报表"),
        ])],
    ),
    C.sample(
        "epic-u09", "epic", "public_services", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("$source", "requirement", "公共服务优化需求", [
            _p(("bg", "背景:当前服务流程仍在调研阶段")),
        ])],
    ),
]

STORY_SAMPLES = [
    C.sample(
        "story-u01", "story", "education", "single",
        source=_src("课程学习", [_p(("t1", "支持学生查看课程学习任务"))]),
        parents=[C.parent("ep1", "epic", "课程学习", [
            _p(("bg", "背景:学生需要随时查看课程学习安排"),
               ("t1", "支持学生按课程查看学习任务"),
               ("t1", "可查看课程作业提交截止时间")),
        ], criteria=[
            ("t1", "未选课学生无法查看作业"),
        ])],
    ),
    C.sample(
        "story-u02", "story", "agriculture", "multi_target",
        parents=[C.parent("ep1", "epic", "种植与灌溉", [
            _p(("t1", "支持按地块登记种植计划"),
               ("t1", "播种后记录种植面积和品种"),
               ("t2", "支持按地块安排灌溉任务"),
               ("t2", "灌溉完成后记录用水数量")),
        ], criteria=[
            ("t1", "种植计划修改需负责人确认"),
            ("t2", "灌溉任务保存后通知执行人员"),
        ])],
    ),
    C.sample(
        "story-u03", "story", "energy", "paraphrase_distractor",
        parents=[C.parent("ep1", "epic", "用电监测告警", [
            _p(("bg", "本史诗旨在提升用电监测水平"),
               ("t1", "支持按区域采集用电设备指标"),
               ("t1", "可收集各区域用电设备的运行数据"),
               ("bg", "说明:本次不涉及电价政策调整"),
               ("t2", "设备指标超过阈值时触发告警"),
               ("t2", "告警按级别通知值班人员")),
        ], criteria=[
            ("t1", "指标数据采集后需校验完整性"),
            ("t2", "告警产生后记录处理状态"),
        ])],
    ),
    C.sample(
        "story-u04", "story", "public_services", "multi_three_bullet",
        parents=[C.parent("ep1", "epic", "事项受理与审批", [
            _b(("t1", "支持申请人填写事项申请表单"),
               ("t2", "支持工作人员审核申请材料"),
               ("t3", "支持向申请人发送审批结果通知"),
               ("t1", "可在表单中上传证明材料"),
               ("t2", "审核时可退回材料并填写原因"),
               ("t3", "审批完成后向申请人推送结果")),
        ], criteria=[
            ("t3", "审批结果通知发送后记录时间"),
            ("t1", "申请表单提交后生成受理编号"),
            ("t2", "材料退回后申请人可重新提交"),
        ])],
    ),
    C.sample(
        "story-u06", "story", "education", "quota_alloc",
        remaining_quota=1,
        parents=[C.parent("ep1", "epic", "作业与考试", [
            _p(("t1", "支持教师发布课程作业"),
               ("t1", "可设置作业提交截止时间"),
               ("t1", "学生提交作业后教师可评分"),
               ("t2", "支持生成班级成绩报表")),
        ], criteria=[
            ("t1", "作业发布后通知选课学生"),
        ], quota_expected_targets=["t1"])],
    ),
    C.sample(
        "story-u07", "story", "public_services", "multi_parent",
        source=_src("事项申报与进度查询", [_p(("t1", "支持事项申报与进度查询"))]),
        parents=[
            C.parent("ep1", "epic", "事项申报", [
                _p(("t1", "支持申请人在线填写事项申请表单"),
                   ("t1", "可上传申请材料并校验完整性")),
            ], criteria=[
                ("t1", "材料缺失时提示补充"),
            ]),
            C.parent("ep2", "epic", "进度查询", [
                _p(("t1", "支持按受理编号查询事项办理进度"),
                   ("t1", "可查看审批节点和办理时间"),
                   ("t2", "支持按日期导出办理记录")),
            ], criteria=[
                ("t1", "受理编号不存在时提示无记录"),
                ("t2", "导出记录仅包含已办结事项"),
            ]),
        ],
    ),
    C.sample(
        "story-u08", "story", "energy", "distractor",
        parents=[C.parent("ep1", "epic", "设备巡检管理", [
            _p(("bg", "目标:提升设备巡检工作效率"),
               ("t1", "支持按区域安排设备巡检任务"),
               ("bg", "系统需兼容现有设备台账接口"),
               ("t1", "可生成巡检计划并通知负责人")),
        ], criteria=[
            ("t1", "巡检计划保存后通知值班人员"),
        ])],
    ),
    C.sample(
        "story-u09", "story", "agriculture", "single_paraphrase",
        parents=[C.parent("ep1", "epic", "农产品质检", [
            _p(("t1", "支持按批次登记农产品质检结果"),
               ("t1", "可记录各批次质量校验结论")),
        ], criteria=[
            ("t1", "质检不合格的批次禁止入库"),
        ])],
    ),
    C.sample(
        "story-u10", "story", "education", "multi_shared_vocab",
        parents=[C.parent("ep1", "epic", "课程与考试分析", [
            _p(("t1", "支持按课程分析学生成绩分布"),
               ("t2", "支持按班级统计考试平均得分"),
               ("t1", "可按学期分析课程成绩指标"),
               ("t2", "可按班级汇总考试成绩数据")),
        ], criteria=[
            ("t1", "分析结果按分数段展示图表"),
            ("t2", "统计结果导出为报表"),
        ])],
    ),
    C.sample(
        "story-u11", "story", "energy", "bullet_multi",
        parents=[C.parent("ep1", "epic", "告警处置与通知", [
            _b(("t1", "支持按级别筛选设备告警"),
               ("t2", "支持向值班人员发送告警通知"),
               ("t1", "可按区域过滤未处理告警"),
               ("t2", "告警处理完成后通知值班人员")),
        ], criteria=[
            ("t1", "筛选结果按告警时间排序"),
            ("t2", "通知发送后记录接收人员"),
        ])],
    ),
    C.sample(
        "story-u05", "story", "public_services", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("ep1", "epic", "服务流程梳理", [
            _p(("bg", "背景:相关事项仍在规划中")),
        ])],
    ),
]

ISSUE_SAMPLES = [
    C.sample(
        "issue-u01", "issue", "education", "merged_issue_with_criteria",
        source=_src("学生选课查询", [_p(("t1", "支持学生查询可选课程"))]),
        parents=[C.parent("st1", "story", "学生选课查询", [
            _p(("bg", "背景:学生选课时需要确认课程时间"),
               ("t1", "支持学生按课程名称查询可选课程"),
               ("t1", "查询结果展示课程剩余名额")),
        ], criteria=[
            ("t1", "查询结果只返回开放选课的课程"),
            ("t1", "未选课学生可查看课程简介"),
        ])],
    ),
    C.sample(
        "issue-u02", "issue", "agriculture", "merged_multi_clause_distractor",
        parents=[C.parent("st1", "story", "农产品入库质检", [
            _p(("t1", "支持仓库管理员办理农产品入库登记"),
               ("t1", "入库时校验农产品批次和数量"),
               ("bg", "说明:本次不涉及冷链设备采购")),
        ], criteria=[
            ("t1", "入库记录保存后可查询"),
        ])],
    ),
    C.sample(
        "issue-u03", "issue", "energy", "merged_paraphrase",
        parents=[C.parent("st1", "story", "用电指标采集", [
            _p(("t1", "支持按区域采集用电设备运行指标"),
               ("t1", "可收集各区域用电设备监测数据"),
               ("t1", "采集完成后保存指标用于分析")),
        ], criteria=[
            ("t1", "指标采集失败时记录错误日志"),
        ])],
    ),
    C.sample(
        "issue-u04", "issue", "public_services", "merged_bullet",
        parents=[C.parent("st1", "story", "事项申报材料", [
            _b(("t1", "支持申请人填写事项申请表单"),
               ("t1", "可在申请表单上传证明材料"),
               ("t1", "提交前校验申请材料完整性")),
        ], criteria=[
            ("t1", "材料缺失时提示需补充的材料"),
        ])],
    ),
    C.sample(
        "issue-u05", "issue", "education", "merged_distractor",
        parents=[C.parent("st1", "story", "课程作业管理", [
            _p(("t1", "支持教师发布课程作业"),
               ("t1", "学生提交作业后教师可评分"),
               ("bg", "系统需兼容现有课程平台数据")),
        ], criteria=[
            ("t1", "作业发布后通知选课学生"),
        ])],
    ),
    C.sample(
        "issue-u06", "issue", "agriculture", "multi_parent_merged",
        source=_src("种植计划与农资库存", [_p(("t1", "支持种植计划与农资库存管理"))]),
        parents=[
            C.parent("st1", "story", "种植计划", [
                _p(("t1", "支持按地块登记种植计划"),
                   ("t1", "可记录播种面积和作物品种")),
            ], criteria=[
                ("t1", "种植计划保存后通知负责人"),
            ]),
            C.parent("st2", "story", "农资库存", [
                _p(("t1", "支持管理农资库存并登记出入库"),
                   ("t1", "库存低于阈值时提醒采购")),
            ], criteria=[
                ("t1", "库存盘点结果生成差异报表"),
            ]),
        ],
    ),
    C.sample(
        "issue-u07", "issue", "energy", "merged_distractor_paraphrase",
        parents=[C.parent("st1", "story", "设备告警处理", [
            _p(("bg", "背景:值班人员需要及时处理设备告警"),
               ("t1", "支持按级别筛选设备告警记录"),
               ("t1", "可按告警级别过滤未处理告警"),
               ("bg", "说明:本次不涉及告警短信费用")),
        ], criteria=[
            ("t1", "告警记录按时间倒序展示"),
        ])],
    ),
    C.sample(
        "issue-u08", "issue", "public_services", "merged_multi_clause",
        parents=[C.parent("st1", "story", "事项办理进度查询", [
            _p(("t1", "支持申请人按受理编号查询办理进度"),
               ("t1", "查询结果展示当前审批节点"),
               ("bg", "目标:减少申请人电话咨询次数"),
               ("t1", "审批完成后展示办结时间")),
        ], criteria=[
            ("t1", "受理编号不存在时提示无记录"),
        ])],
    ),
    C.sample(
        "issue-u09", "issue", "education", "merged_paraphrase_short",
        parents=[C.parent("st1", "story", "考试成绩查询", [
            _p(("t1", "支持学生按课程查询考试成绩"),
               ("t1", "可查看已修课程的成绩和学分")),
        ], criteria=[
            ("t1", "未登录学生无法查询成绩"),
        ])],
    ),
    C.sample(
        "issue-u10", "issue", "energy", "multi_parent_merged",
        source=_src("用电监测与账单", [_p(("t1", "支持用电监测与账单管理"))]),
        parents=[
            C.parent("st1", "story", "用电监测", [
                _p(("t1", "支持按区域采集用电设备指标"),
                   ("t1", "用电指标超过阈值时自动告警")),
            ], criteria=[
                ("t1", "采集指标保存后可用于分析"),
            ]),
            C.parent("st2", "story", "用电账单", [
                _p(("t1", "支持按账单周期统计用电费用"),
                   ("t1", "费用报表按部门汇总支出")),
            ], criteria=[
                ("t1", "费用报表按月生成"),
            ]),
        ],
    ),
    C.sample(
        "issue-u11", "issue", "agriculture", "refusal_insufficient_input",
        expect_refusal=True,
        parents=[C.parent("st1", "story", "农业发展研究", [
            _p(("bg", "背景:相关方案仍在讨论中")),
        ])],
    ),
]

ALL_SAMPLES = EPIC_SAMPLES + STORY_SAMPLES + ISSUE_SAMPLES


def records():
    return [C.build_sample(spec) for spec in ALL_SAMPLES]


def main():
    base = os.path.dirname(os.path.abspath(__file__))
    out = os.path.join(base, "heldout_unseen.jsonl")
    recs = records()
    ids = C.write_jsonl(out, recs)
    print("heldout_unseen=%d path=%s" % (len(ids), out))


if __name__ == "__main__":
    main()
