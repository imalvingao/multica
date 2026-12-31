# Independent unseen held-out grouping report (frozen split-restricted-v1 reference model)

This report evaluates the frozen integer logistic model on an
independently hand-authored unseen set (`corpus/heldout_unseen.jsonl`, 33
synthetic samples). The new topics (`education`, `agriculture`, `energy`,
`public_services`) are disjoint from train (`project`, `crm`, `ecommerce`,
`content`, `finance`, `devops`), dev (`manufacturing`, `hotel`) and the
original held-out split (`logistics`, `iot`, `healthcare`, `analytics`). No
clause text in the unseen set occurs in the older splits. All corpus data
is synthetic and self-authored; see `docs/corpus-and-annotations.md`.

## Pre-annotation freeze and independence

- The unseen pre-annotations, authoring script and summary
  (`docs/unseen-heldout-preannotation.md`) were committed in `33eade74c973f60f89c4e682460ad3f5b1e9d413`
  **before** the frozen model was run on the new set. That commit contains
  no model output, score, failure analysis or threshold change for these
  samples.
- Frozen artifact: `tools/split-model/weights/weights.bin` sha256 `2d53e5e25bfe2ad8b404964af0ae03107dff5c5134ca23be8bf0244eefe31b6f` (172 bytes).
  Feature table, thresholds, training data and evaluation rules were not
  changed after the pre-annotation commit.
- The evaluation functions (`evaluate_record`, `evaluate`,
  `ablated_model`, `summarize`) are imported unchanged from
  `evaluate_split_model.py`; this script only supplies the new corpus and
  output names.
- The original held-out set and its reports are retained unchanged as
  regression history. That original set was inspected during the earlier
  development diagnosis, so its report wording that the held-out split
  "is never used for tuning" applies to threshold selection only and does
  not make that set an untouched blind test. The set in this report is the
  independent unseen evaluation.

## Reproducibility

- `corpus/train.jsonl` sha256 `481ec6813ef9cb2fbfafe79b158ce69b9a44709dd8280016eaef8e5c5c066b7b`
- `corpus/dev.jsonl` sha256 `1a6c8cb08fe768612cf4465e0c1bb4fdb0ff7f8fe1bf0caa1360acc4083ffbea`
- `corpus/heldout.jsonl` sha256 `2d6229b1c02fcd479d3c39d9c6e5a1884f31e84e88c06d645ac551f72ab41ec7`
- `corpus/heldout_unseen.jsonl` sha256 `750f1b0b9aa646bcbe46646272195cfa964968ec04747336cc99f5c02dfaf74b`
- clause threshold: `2375546`, pair threshold: `2057079`, weight scale: `4096`, feature scale: `1000`
- train: `python3 tools/split-model/train_split_model.py --corpus tools/split-model/corpus --out tools/split-model/weights`
- original held-out eval (regression): `python3 tools/split-model/evaluate_split_model.py --corpus tools/split-model/corpus --weights tools/split-model/weights --out tools/split-model/reports`
- unseen eval: `python3 tools/split-model/evaluate_unseen.py --corpus tools/split-model/corpus --weights tools/split-model/weights --out tools/split-model/reports`

## Per-step result against acceptance 9/10

| step | grouping samples | grouping passed | refusal samples | refusal passed | fabricated failures | meets >= 9/10 grouping |
|---|---|---|---|---|---|---|
| epic | 10 | 3 | 1 | 1 | 0 | no |
| story | 10 | 1 | 1 | 1 | 0 | no |
| issue | 10 | 10 | 1 | 1 | 0 | yes |

Overall passed samples: 17/33 (grouping and refusal, all checks).

## Threshold and parameter basis

- Features are the fixed 37-entry integer table in
  `split_features.py`; weights are trained with full-batch logistic
  regression (L2=0.05, lr=0.5, 1200 iterations, class-balanced, features
  normalized by 1000) on the train split and quantized with weight scale
  4096.
- Thresholds were selected on the dev split only by integer F1, then
  accuracy, then higher threshold. Dev clause F1=1.0 (total=87, tp=60, fp=0, fn=0); dev pair F1=0.958333 (total=58, tp=23, fp=2, fn=0).
  Dev metrics are recorded in `weights/manifest.json`. The unseen set was
  not used to select thresholds, features, training data or post-processing.
- Inference is integer-only (`sum(w_i * f_i)` compared with the integer
  threshold), so the reported numbers are reproducible from the weights
  blob and corpus files alone.

## Per-example comparison

### epic-u01 (epic, single_paraphrase)

- result: PASS
- fabrication check: PASS
- parent `$source` (选课报名管理)
  - pre-label: 支持学生按课程名称查询可选课程,可按课程编号检索本学期开设课程,查询结果展示课程剩余名额与上课时间 [crit: 查询结果只返回状态为开放的课程]
  - model: 支持学生按课程名称查询可选课程,可按课程编号检索本学期开设课程,查询结果展示课程剩余名额与上课时间 [crit: 查询结果只返回状态为开放的课程]

### epic-u02 (epic, multi_target)

- result: FAIL
- fabrication check: PASS
- parent `$source` (在线考试与成绩管理)
  - pre-label: 支持教师创建考试并设置考试时间,考试开始前可调整试题顺序和分值 [crit: 考试时间结束后禁止学生进入考场] | 支持学生提交答卷并自动保存草稿,提交后的答卷由教师评分并登记成绩 [crit: 成绩发布后学生可查看得分]
  - model: 支持教师创建考试并设置考试时间 [crit: 考试时间结束后禁止学生进入考场] | 考试开始前可调整试题顺序和分值 | 支持学生提交答卷并自动保存草稿,提交后的答卷由教师评分并登记成绩 [crit: 成绩发布后学生可查看得分]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 1), (2, 3)]:got=[(0,), (1,), (2, 3)]; criteria-mismatch:$source

### epic-u03 (epic, multi_target_three_distractor_paraphrase)

- result: FAIL
- fabrication check: PASS
- parent `$source` (农田种植计划与采收管理)
  - pre-label: 支持按地块制定种植计划并记录作物品种,可按季节排期安排播种与施肥任务 [crit: 种植计划保存后同步到负责人] | 支持采集作物生长指标并上报异常,可按区域汇总各作物生长指标 [crit: 指标异常时触发通知]
  - model: 支持按地块制定种植计划并记录作物品种 [crit: 种植计划保存后同步到负责人] | 可按季节排期安排播种与施肥任务 | 支持采集作物生长指标并上报异常 [crit: 指标异常时触发通知] | 可按区域汇总各作物生长指标
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(1, 2), (4, 5)]:got=[(1,), (2,), (4,), (5,)]; criteria-mismatch:$source

### epic-u04 (epic, distractor_embedded_paraphrase)

- result: FAIL
- fabrication check: PASS
- parent `$source` (用电监测与费用管理)
  - pre-label: 支持采集各区域用电设备运行指标,可按设备类型收集设备运行数据 [crit: 采集数据缺失时标记异常] | 支持按账单周期统计用电费用,可按部门汇总当期用电支出 [crit: 费用报表按月生成]
  - model: 支持采集各区域用电设备运行指标 | 支持按账单周期统计用电费用 [crit: 费用报表按月生成] | 可按部门汇总当期用电支出 | 可按设备类型收集设备运行数据 [crit: 采集数据缺失时标记异常]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 4), (1, 3)]:got=[(0,), (1,), (3,), (4,)]; criteria-mismatch:$source

### epic-u05 (epic, single_target_criteria)

- result: FAIL
- fabrication check: PASS
- parent `$source` (政务事项网上申报)
  - pre-label: 支持申请人在线填写事项申请表单,可上传申请材料并校验材料完整性,提交成功后生成受理编号并发送通知 [crit: 受理编号提交后不可修改; 材料缺失时提示需补充的具体材料]
  - model: 支持申请人在线填写事项申请表单 | 可上传申请材料并校验材料完整性 [crit: 材料缺失时提示需补充的具体材料] | 提交成功后生成受理编号并发送通知 [crit: 受理编号提交后不可修改]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(1, 2, 3)]:got=[(1,), (2,), (3,)]; criteria-mismatch:$source

### epic-u06 (epic, quota_alloc)

- result: PASS
- fabrication check: PASS
- parent `$source` (课程评价与成绩查询)
  - pre-label: 支持学生按课程查询成绩,可按学期检索已修课程成绩,成绩查询结果展示课程学分 [crit: 未登录学生无法查询成绩]
  - model: 支持学生按课程查询成绩,可按学期检索已修课程成绩,成绩查询结果展示课程学分 [crit: 未登录学生无法查询成绩]

### epic-u07 (epic, bullet_multi_paraphrase)

- result: FAIL
- fabrication check: PASS
- parent `$source` (农产品仓储与质检)
  - pre-label: 支持仓库管理员办理农产品入库登记,入库时需要核对批次和数量 [crit: 入库记录保存后可查询] | 支持按批次抽查农产品质量,质检结果按批次登记并上报 [crit: 质检不合格批次禁止出库]
  - model: 支持仓库管理员办理农产品入库登记 [crit: 入库记录保存后可查询] | 支持按批次抽查农产品质量 | 入库时需要核对批次和数量,质检结果按批次登记并上报 [crit: 质检不合格批次禁止出库]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0,), (1,), (2, 3)]; criteria-mismatch:$source

### epic-u08 (epic, multi_shared_vocab)

- result: FAIL
- fabrication check: PASS
- parent `$source` (设备运维与告警处置)
  - pre-label: 支持按区域监测发电设备运行状态,可监控各区域设备运行指标 [crit: 监测指标超过阈值时触发告警] | 支持按级别筛选设备告警记录,可按时间过滤历史告警 [crit: 告警记录按时间倒序展示]
  - model: 支持按区域监测发电设备运行状态,可监控各区域设备运行指标 | 支持按级别筛选设备告警记录 [crit: 告警记录按时间倒序展示] | 可按时间过滤历史告警 [crit: 监测指标超过阈值时触发告警]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]; criteria-mismatch:$source

### epic-u09 (epic, refusal_insufficient_input, refusal expected)

- result: PASS (refused)
- fabrication check: PASS (empty output)

### epic-u10 (epic, short_single_paraphrase)

- result: PASS
- fabrication check: PASS
- parent `$source` (办事进度通知)
  - pre-label: 支持向申请人发送事项办理进度通知,事项审批完成后提醒申请人领取结果 [crit: 每次发送通知记录发送时间]
  - model: 支持向申请人发送事项办理进度通知,事项审批完成后提醒申请人领取结果 [crit: 每次发送通知记录发送时间]

### epic-u11 (epic, multi_target)

- result: FAIL
- fabrication check: PASS
- parent `$source` (灌溉计划与物资管理)
  - pre-label: 支持按地块生成灌溉计划,可按天气调整灌溉排期 [crit: 灌溉计划保存后通知负责人] | 支持管理农资库存并登记出入库,农资库存低于阈值时提醒采购 [crit: 库存盘点结果生成差异报表]
  - model: 支持按地块生成灌溉计划 | 支持管理农资库存并登记出入库 [crit: 库存盘点结果生成差异报表] | 可按天气调整灌溉排期 | 农资库存低于阈值时提醒采购 [crit: 灌溉计划保存后通知负责人]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0,), (1,), (2,), (3,)]; criteria-mismatch:$source

### issue-u01 (issue, merged_issue_with_criteria)

- result: PASS
- fabrication check: PASS
- parent `st1` (学生选课查询)
  - pre-label: 支持学生按课程名称查询可选课程,查询结果展示课程剩余名额 [crit: 未选课学生可查看课程简介; 查询结果只返回开放选课的课程]
  - model: 支持学生按课程名称查询可选课程,查询结果展示课程剩余名额 [crit: 未选课学生可查看课程简介; 查询结果只返回开放选课的课程]

### issue-u02 (issue, merged_multi_clause_distractor)

- result: PASS
- fabrication check: PASS
- parent `st1` (农产品入库质检)
  - pre-label: 支持仓库管理员办理农产品入库登记,入库时校验农产品批次和数量 [crit: 入库记录保存后可查询]
  - model: 支持仓库管理员办理农产品入库登记,入库时校验农产品批次和数量 [crit: 入库记录保存后可查询]

### issue-u03 (issue, merged_paraphrase)

- result: PASS
- fabrication check: PASS
- parent `st1` (用电指标采集)
  - pre-label: 支持按区域采集用电设备运行指标,可收集各区域用电设备监测数据,采集完成后保存指标用于分析 [crit: 指标采集失败时记录错误日志]
  - model: 支持按区域采集用电设备运行指标,可收集各区域用电设备监测数据,采集完成后保存指标用于分析 [crit: 指标采集失败时记录错误日志]

### issue-u04 (issue, merged_bullet)

- result: PASS
- fabrication check: PASS
- parent `st1` (事项申报材料)
  - pre-label: 支持申请人填写事项申请表单,可在申请表单上传证明材料,提交前校验申请材料完整性 [crit: 材料缺失时提示需补充的材料]
  - model: 支持申请人填写事项申请表单,可在申请表单上传证明材料,提交前校验申请材料完整性 [crit: 材料缺失时提示需补充的材料]

### issue-u05 (issue, merged_distractor)

- result: PASS
- fabrication check: PASS
- parent `st1` (课程作业管理)
  - pre-label: 支持教师发布课程作业,学生提交作业后教师可评分 [crit: 作业发布后通知选课学生]
  - model: 支持教师发布课程作业,学生提交作业后教师可评分 [crit: 作业发布后通知选课学生]

### issue-u06 (issue, multi_parent_merged)

- result: PASS
- fabrication check: PASS
- parent `st1` (种植计划)
  - pre-label: 支持按地块登记种植计划,可记录播种面积和作物品种 [crit: 种植计划保存后通知负责人]
  - model: 支持按地块登记种植计划,可记录播种面积和作物品种 [crit: 种植计划保存后通知负责人]
- parent `st2` (农资库存)
  - pre-label: 支持管理农资库存并登记出入库,库存低于阈值时提醒采购 [crit: 库存盘点结果生成差异报表]
  - model: 支持管理农资库存并登记出入库,库存低于阈值时提醒采购 [crit: 库存盘点结果生成差异报表]

### issue-u07 (issue, merged_distractor_paraphrase)

- result: PASS
- fabrication check: PASS
- parent `st1` (设备告警处理)
  - pre-label: 支持按级别筛选设备告警记录,可按告警级别过滤未处理告警 [crit: 告警记录按时间倒序展示]
  - model: 支持按级别筛选设备告警记录,可按告警级别过滤未处理告警 [crit: 告警记录按时间倒序展示]

### issue-u08 (issue, merged_multi_clause)

- result: PASS
- fabrication check: PASS
- parent `st1` (事项办理进度查询)
  - pre-label: 支持申请人按受理编号查询办理进度,查询结果展示当前审批节点,审批完成后展示办结时间 [crit: 受理编号不存在时提示无记录]
  - model: 支持申请人按受理编号查询办理进度,查询结果展示当前审批节点,审批完成后展示办结时间 [crit: 受理编号不存在时提示无记录]

### issue-u09 (issue, merged_paraphrase_short)

- result: PASS
- fabrication check: PASS
- parent `st1` (考试成绩查询)
  - pre-label: 支持学生按课程查询考试成绩,可查看已修课程的成绩和学分 [crit: 未登录学生无法查询成绩]
  - model: 支持学生按课程查询考试成绩,可查看已修课程的成绩和学分 [crit: 未登录学生无法查询成绩]

### issue-u10 (issue, multi_parent_merged)

- result: PASS
- fabrication check: PASS
- parent `st1` (用电监测)
  - pre-label: 支持按区域采集用电设备指标,用电指标超过阈值时自动告警 [crit: 采集指标保存后可用于分析]
  - model: 支持按区域采集用电设备指标,用电指标超过阈值时自动告警 [crit: 采集指标保存后可用于分析]
- parent `st2` (用电账单)
  - pre-label: 支持按账单周期统计用电费用,费用报表按部门汇总支出 [crit: 费用报表按月生成]
  - model: 支持按账单周期统计用电费用,费用报表按部门汇总支出 [crit: 费用报表按月生成]

### issue-u11 (issue, refusal_insufficient_input, refusal expected)

- result: PASS (refused)
- fabrication check: PASS (empty output)

### story-u01 (story, single)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (课程学习)
  - pre-label: 支持学生按课程查看学习任务,可查看课程作业提交截止时间 [crit: 未选课学生无法查看作业]
  - model: 支持学生按课程查看学习任务 [crit: 未选课学生无法查看作业] | 可查看课程作业提交截止时间
  - deviation: grouping differs
- failures: grouping-mismatch:ep1:expected=[(1, 2)]:got=[(1,), (2,)]

### story-u02 (story, multi_target)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (种植与灌溉)
  - pre-label: 支持按地块登记种植计划,播种后记录种植面积和品种 [crit: 种植计划修改需负责人确认] | 支持按地块安排灌溉任务,灌溉完成后记录用水数量 [crit: 灌溉任务保存后通知执行人员]
  - model: 支持按地块登记种植计划 [crit: 种植计划修改需负责人确认] | 播种后记录种植面积和品种 | 支持按地块安排灌溉任务 [crit: 灌溉任务保存后通知执行人员] | 灌溉完成后记录用水数量
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 1), (2, 3)]:got=[(0,), (1,), (2,), (3,)]; criteria-mismatch:ep1

### story-u03 (story, paraphrase_distractor)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (用电监测告警)
  - pre-label: 支持按区域采集用电设备指标,可收集各区域用电设备的运行数据 [crit: 指标数据采集后需校验完整性] | 设备指标超过阈值时触发告警,告警按级别通知值班人员 [crit: 告警产生后记录处理状态]
  - model: 支持按区域采集用电设备指标,可收集各区域用电设备的运行数据 [crit: 指标数据采集后需校验完整性] | 设备指标超过阈值时触发告警 [crit: 告警产生后记录处理状态] | 告警按级别通知值班人员
  - deviation: grouping differs
- failures: grouping-mismatch:ep1:expected=[(1, 2), (4, 5)]:got=[(1, 2), (4,), (5,)]

### story-u04 (story, multi_three_bullet)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (事项受理与审批)
  - pre-label: 支持申请人填写事项申请表单,可在表单中上传证明材料 [crit: 申请表单提交后生成受理编号] | 支持工作人员审核申请材料,审核时可退回材料并填写原因 [crit: 材料退回后申请人可重新提交] | 支持向申请人发送审批结果通知,审批完成后向申请人推送结果 [crit: 审批结果通知发送后记录时间]
  - model: 支持申请人填写事项申请表单 [crit: 申请表单提交后生成受理编号] | 支持工作人员审核申请材料,支持向申请人发送审批结果通知,审批完成后向申请人推送结果 [crit: 审批结果通知发送后记录时间; 材料退回后申请人可重新提交] | 可在表单中上传证明材料 | 审核时可退回材料并填写原因
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 3), (1, 4), (2, 5)]:got=[(0,), (1, 2, 5), (3,), (4,)]; criteria-mismatch:ep1

### story-u05 (story, refusal_insufficient_input, refusal expected)

- result: PASS (refused)
- fabrication check: PASS (empty output)

### story-u06 (story, quota_alloc)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (作业与考试)
  - pre-label: 支持教师发布课程作业,可设置作业提交截止时间,学生提交作业后教师可评分 [crit: 作业发布后通知选课学生]
  - model: 可设置作业提交截止时间,学生提交作业后教师可评分
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
  - deviation: expected quota target missing
- failures: grouping-mismatch:ep1:expected=[(0, 1, 2)]:got=[(1, 2)]; criteria-mismatch:ep1; quota-target-missing:ep1:t1

### story-u07 (story, multi_parent)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (事项申报)
  - pre-label: 支持申请人在线填写事项申请表单,可上传申请材料并校验完整性 [crit: 材料缺失时提示补充]
  - model: 支持申请人在线填写事项申请表单 | 可上传申请材料并校验完整性 [crit: 材料缺失时提示补充]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- parent `ep2` (进度查询)
  - pre-label: 支持按受理编号查询事项办理进度,可查看审批节点和办理时间 [crit: 受理编号不存在时提示无记录] | 支持按日期导出办理记录 [crit: 导出记录仅包含已办结事项]
  - model: 支持按受理编号查询事项办理进度 | 可查看审批节点和办理时间 | 支持按日期导出办理记录 [crit: 受理编号不存在时提示无记录; 导出记录仅包含已办结事项]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 1)]:got=[(0,), (1,)]; criteria-mismatch:ep1; grouping-mismatch:ep2:expected=[(0, 1), (2,)]:got=[(0,), (1,), (2,)]; criteria-mismatch:ep2

### story-u08 (story, distractor)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (设备巡检管理)
  - pre-label: 支持按区域安排设备巡检任务,可生成巡检计划并通知负责人 [crit: 巡检计划保存后通知值班人员]
  - model: 支持按区域安排设备巡检任务 | 可生成巡检计划并通知负责人 [crit: 巡检计划保存后通知值班人员]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(1, 3)]:got=[(1,), (3,)]; criteria-mismatch:ep1

### story-u09 (story, single_paraphrase)

- result: PASS
- fabrication check: PASS
- parent `ep1` (农产品质检)
  - pre-label: 支持按批次登记农产品质检结果,可记录各批次质量校验结论 [crit: 质检不合格的批次禁止入库]
  - model: 支持按批次登记农产品质检结果,可记录各批次质量校验结论 [crit: 质检不合格的批次禁止入库]

### story-u10 (story, multi_shared_vocab)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (课程与考试分析)
  - pre-label: 支持按课程分析学生成绩分布,可按学期分析课程成绩指标 [crit: 分析结果按分数段展示图表] | 支持按班级统计考试平均得分,可按班级汇总考试成绩数据 [crit: 统计结果导出为报表]
  - model: 支持按课程分析学生成绩分布,可按学期分析课程成绩指标 | 支持按班级统计考试平均得分,可按班级汇总考试成绩数据 [crit: 分析结果按分数段展示图表; 统计结果导出为报表]
  - deviation: acceptance-clause assignment differs
- failures: criteria-mismatch:ep1

### story-u11 (story, bullet_multi)

- result: FAIL
- fabrication check: PASS
- parent `ep1` (告警处置与通知)
  - pre-label: 支持按级别筛选设备告警,可按区域过滤未处理告警 [crit: 筛选结果按告警时间排序] | 支持向值班人员发送告警通知,告警处理完成后通知值班人员 [crit: 通知发送后记录接收人员]
  - model: 支持按级别筛选设备告警,支持向值班人员发送告警通知,可按区域过滤未处理告警,告警处理完成后通知值班人员 [crit: 筛选结果按告警时间排序; 通知发送后记录接收人员]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 2), (1, 3)]:got=[(0, 1, 2, 3)]; criteria-mismatch:ep1

## Deviation and failure summary

- `criteria-mismatch`: 15 occurrence(s)
- `grouping-mismatch`: 16 occurrence(s)
- `quota-target-missing`: 1 occurrence(s)
- fabrication check across all examples: 0 fabricated failure(s).
- grouping mismatches by predicted/expected group count: split=14, merge=1, same-count-but-different-membership=1.
- unexpected refusals: none.
- epic failed ids: epic-u02, epic-u03, epic-u04, epic-u05, epic-u07, epic-u08, epic-u11
- story failed ids: story-u01, story-u02, story-u03, story-u04, story-u06, story-u07, story-u08, story-u10, story-u11
- issue failed ids: none

Observed failure patterns (post-hoc analysis only; nothing below was
applied back to the frozen model):

- `epic` and `story` grouping failures are dominated by the pair head
  splitting same-target paraphrases into separate items (split direction).
  The second clause often reuses the same object or scenario with different
  wording, while the learned pair features were trained on generated
  templates whose paraphrase variation is narrower than hand-written text.
- A few pairs merge clauses from different target groups (merge direction),
  especially when a criteria clause shares vocabulary with another target
  group; criteria assignment then fails as a consequence of the grouping
  error.
- The `issue` step passes all 10 grouping samples because its contract
  always merges each parent into exactly one item; that result exercises the
  merge/refusal/schema path, not multi-target discrimination.
- Clause classification drops at least one target clause in the quota
  allocation failure, showing that a lower threshold or higher recall would
  be needed, but recalibration must happen on a separate development set.
- No fabricated clause text, title or criteria was emitted; refusal
  behavior was correct on all 3 refusal samples.

Retraining suggestions for a future iteration (not applied here):

- Build a new development corpus with hand-authored paraphrase pairs and
  cross-topic wording, and calibrate clause recall and pair thresholds on it
  instead of the generated dev split.
- Add training pairs where the same target is expressed with weak lexical
  overlap (shared scenario/object context rather than shared verbs), and
  hard negatives from different targets that share an action or object.
- Add features for criteria-to-clause semantic overlap or position so that
  acceptance clauses are assigned after clustering without leaking across
  groups.
- Treat this unseen set as regression evidence only after this report; any
  model or threshold change must be evaluated on a further unseen set.

## Offline ablation (learned weights removed)

Ablations reuse the same unseen corpus, lexicons, feature code and
thresholds, and only zero out parts of the learned weight vector at
evaluation time:

- `zero-all`: all weights 0; clause score 0 is below the positive clause
  threshold, so the model refuses every sample instead of fabricating.
- `zero-clause-head`: learned clause target-likeness weights removed;
  clause selection collapses to refusal.
- `zero-pair-head`: learned pair same-target weights removed; all target
  clauses collapse into one cluster per parent, so merged `issue` samples
  (and refusals) still match while multi-target grouping fails.

| mode | epic passed | story passed | issue passed | total passed / total |
|---|---|---|---|---|
| none | 3/10 (+refusal 1/1) | 1/10 (+refusal 1/1) | 10/10 (+refusal 1/1) | 17/33 |
| zero-all | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 3/33 |
| zero-clause-head | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 3/33 |
| zero-pair-head | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 10/10 (+refusal 1/1) | 13/33 |

Interpretation: removing the learned weights collapses grouping performance,
so the learned weights do contribute; the exact per-example failures for
each ablation mode are in `ablation_unseen.json`.

## Explicit acceptance statement

- epic: 3/10 grouping samples match the pre-label grouping with no fabrication (0 fabricated failure(s)) and correct acceptance assignment; this does NOT meet the "at least 9 of 10 per step" bar.
- story: 1/10 grouping samples match the pre-label grouping with no fabrication (0 fabricated failure(s)) and correct acceptance assignment; this does NOT meet the "at least 9 of 10 per step" bar.
- issue: 10/10 grouping samples match the pre-label grouping with no fabrication (0 fabricated failure(s)) and correct acceptance assignment; this meets the "at least 9 of 10 per step" bar.

Answer to the acceptance criterion "at least 9 of 10 per step match the
pre-label target grouping with no fabrication": it is NOT met for `epic`
and `story`; it is met for `issue`. The frozen model is therefore not
production qualified. No score was chased by changing the model or
re-evaluating on the same set.

Scope note: this is reference-model unseen evidence only. The compiled
module build, double build digest, sandbox probe and repeated executions
are a separate follow-up.

