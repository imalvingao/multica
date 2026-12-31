# Held-out grouping report (split-restricted-v1 reference model)

This report compares the authored pre-label grouping with what the trained
integer logistic model produces on held-out synthetic samples. Each
held-out topic (logistics, iot, healthcare, analytics) is disjoint from
the training and dev topics, and the samples were hand-written for
held-out evaluation. The corpus itself is synthetic and self-authored; see
`../docs/corpus-and-annotations.md`.

Development transparency: thresholds and hyperparameters were selected on
the dev split only. The held-out split was inspected during development
diagnosis (failure patterns, not per-sample overrides), and the corpus
paraphrase templates were made more diverse as a result. The numbers below
are for the frozen model artifact identified by its sha256; treat them as
one complete evaluation of that artifact, not as an untouched blind test.

## Reproducibility

- weights: `tools/split-model/weights` (sha256 `2d53e5e25bfe2ad8b404964af0ae03107dff5c5134ca23be8bf0244eefe31b6f`, 172 bytes)
- dev: `corpus/dev.jsonl` sha256 `1a6c8cb08fe768612cf4465e0c1bb4fdb0ff7f8fe1bf0caa1360acc4083ffbea`
- heldout: `corpus/heldout.jsonl` sha256 `2d6229b1c02fcd479d3c39d9c6e5a1884f31e84e88c06d645ac551f72ab41ec7`
- clause threshold: `2375546`, pair threshold: `2057079`, weight scale: `4096`, feature scale: `1000`
- train: `python3 tools/split-model/train_split_model.py --corpus tools/split-model/corpus --out tools/split-model/weights`
- eval: `python3 tools/split-model/evaluate_split_model.py --corpus tools/split-model/corpus --weights tools/split-model/weights --out tools/split-model/reports`

## Per-step result against acceptance 9/10

| step | grouping samples | grouping passed | refusal samples | refusal passed | meets >= 9/10 grouping |
|---|---|---|---|---|---|
| epic | 10 | 4 | 1 | 1 | no |
| story | 10 | 5 | 1 | 1 | no |
| issue | 10 | 10 | 1 | 1 | yes |

## Threshold and parameter basis

- Features are fixed integer tables (`split_features.py`); weights are
  trained with full-batch logistic regression (L2=0.05, lr=0.5, 1200 iterations, class-balanced, features normalized by 1000) on the train split and quantized with weight scale 4096.
- Thresholds are chosen on the dev split only by integer F1, then
  accuracy, then higher threshold; the held-out split is never used for
  tuning. Dev metrics are recorded in `weights/manifest.json`.
- Inference is integer-only (`sum(w_i * f_i)` compared to the integer
  threshold), so the reported numbers are reproducible from the
  weights blob alone.

## Per-example comparison

### epic-h01 (epic, single_paraphrase)

- result: FAIL
- parent `$source` (运单跟踪需求)
  - pre-label: 支持按运单号查询包裹当前的配送状态,可按运单号检索运单的实时轨迹信息,查询结果需要展示最新签收记录 [crit: 查询结果按时间倒序展示; 输入不存在的运单号时提示无记录]
  - model: 支持按运单号查询包裹当前的配送状态,可按运单号检索运单的实时轨迹信息 | 查询结果需要展示最新签收记录 [crit: 查询结果按时间倒序展示; 输入不存在的运单号时提示无记录]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(1, 2, 3)]:got=[(1, 2), (3,)]; criteria-mismatch:$source

### epic-h02 (epic, multi_target)

- result: PASS
- parent `$source` (仓储出入库与车辆调度需求)
  - pre-label: 支持仓库管理员办理货物入库并记录批次信息,货物出库时需要校验批次与数量 [crit: 入库记录保存后立即可查] | 支持按线路分配车辆和司机,可调度司机执行当日配送任务 [crit: 分配车辆后通知司机]
  - model: 支持仓库管理员办理货物入库并记录批次信息,货物出库时需要校验批次与数量 [crit: 入库记录保存后立即可查] | 支持按线路分配车辆和司机,可调度司机执行当日配送任务 [crit: 分配车辆后通知司机]

### epic-h03 (epic, multi_target_three_distractor_paraphrase)

- result: PASS
- parent `$source` (设备监测告警需求)
  - pre-label: 支持按区域采集传感器指标数据,可按设备类型收集传感器上报的指标 | 当指标超过阈值时自动触发告警,支持按级别筛选告警记录 [crit: 告警产生后通知值班人员] | 支持远程下发固件升级任务,固件升级完成后重启设备 [crit: 升级失败时恢复原有固件版本]
  - model: 支持按区域采集传感器指标数据,可按设备类型收集传感器上报的指标 | 当指标超过阈值时自动触发告警,支持按级别筛选告警记录 [crit: 告警产生后通知值班人员] | 支持远程下发固件升级任务,固件升级完成后重启设备 [crit: 升级失败时恢复原有固件版本]

### epic-h04 (epic, distractor_embedded_paraphrase)

- result: FAIL
- parent `$source` (预约挂号需求)
  - pre-label: 支持患者按科室预约挂号,预约成功后向患者发送通知 [crit: 预约成功后向患者发送通知] | 支持按日期和医生筛选号源,可按医生排班过滤可预约时段 [crit: 筛选结果按日期升序排列]
  - model: 支持患者按科室预约挂号 | 支持按日期和医生筛选号源 [crit: 筛选结果按日期升序排列] | 可按医生排班过滤可预约时段 | 预约成功后向患者发送通知 [crit: 预约成功后向患者发送通知]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 4), (1, 3)]:got=[(0,), (1,), (3,), (4,)]; criteria-mismatch:$source

### epic-h05 (epic, single_target_criteria)

- result: FAIL
- parent `$source` (报表导出需求)
  - pre-label: 支持在报表页面按日期筛选数据,筛选后的数据可以导出为表格文件,导出任务完成后发送提醒 [crit: 导出文件只包含筛选日期范围内的数据; 未授权成员无法导出报表数据]
  - model: 支持在报表页面按日期筛选数据,筛选后的数据可以导出为表格文件 [crit: 导出文件只包含筛选日期范围内的数据; 未授权成员无法导出报表数据] | 导出任务完成后发送提醒
  - deviation: grouping differs
- failures: grouping-mismatch:$source:expected=[(1, 2, 3)]:got=[(1, 2), (3,)]

### epic-h06 (epic, quota_alloc)

- result: PASS
- parent `$source` (车辆调度与签收需求)
  - pre-label: 支持按线路分配车辆和司机,可按线路调度车辆执行配送任务,分配完成后通知司机接收任务 [crit: 车辆分配后司机收到任务通知]
  - model: 支持按线路分配车辆和司机,可按线路调度车辆执行配送任务,分配完成后通知司机接收任务 [crit: 车辆分配后司机收到任务通知]

### epic-h07 (epic, bullet_multi_paraphrase)

- result: FAIL
- parent `$source` (设备远程运维需求)
  - pre-label: 支持批量下发设备配置,可批量下发配置到指定设备 | 实时监测传感器指标变化,指标异常时触发告警通知
  - model: 支持批量下发设备配置,可批量下发配置到指定设备 | 实时监测传感器指标变化 | 指标异常时触发告警通知
  - deviation: grouping differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]

### epic-h08 (epic, multi_shared_vocab)

- result: FAIL
- parent `$source` (看板权限与分析需求)
  - pre-label: 支持管理员为成员分配看板权限,可邀请成员并授予看板查看权限 [crit: 成员未授权时无法查看看板] | 支持按区域分析销售数据指标,可按维度统计各区域指标数据 [crit: 指标数据按维度汇总展示]
  - model: 支持管理员为成员分配看板权限,可邀请成员并授予看板查看权限 [crit: 成员未授权时无法查看看板] | 支持按区域分析销售数据指标 | 可按维度统计各区域指标数据 [crit: 指标数据按维度汇总展示]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]; criteria-mismatch:$source

### epic-h09 (epic, refusal_insufficient_input, refusal expected)

- result: PASS (refused)

### epic-h10 (epic, short_single_paraphrase)

- result: PASS
- parent `$source` (复诊提醒需求)
  - pre-label: 支持向患者发送复诊提醒,可按预约时间提醒患者复诊 [crit: 提醒发送后记录通知时间]
  - model: 支持向患者发送复诊提醒,可按预约时间提醒患者复诊 [crit: 提醒发送后记录通知时间]

### epic-h11 (epic, multi_target)

- result: FAIL
- parent `$source` (订阅推送需求)
  - pre-label: 支持按日期生成分析报告,可生成指定日期的数据报表 [crit: 生成报告后自动发送给管理员] | 支持订阅看板并按时段推送,可按渠道订阅指标周报 [crit: 订阅看板后新数据推送提醒]
  - model: 支持按日期生成分析报告,可生成指定日期的数据报表 [crit: 生成报告后自动发送给管理员] | 支持订阅看板并按时段推送 [crit: 订阅看板后新数据推送提醒] | 可按渠道订阅指标周报
  - deviation: grouping differs
- failures: grouping-mismatch:$source:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]

### issue-h01 (issue, merged_issue_with_criteria)

- result: PASS
- parent `st1` (按运单号查询包裹状态)
  - pre-label: 支持按运单号查询包裹配送状态,查询结果展示最新签收记录 [crit: 查询结果按时间倒序展示; 输入不存在的运单号时提示无记录]
  - model: 支持按运单号查询包裹配送状态,查询结果展示最新签收记录 [crit: 查询结果按时间倒序展示; 输入不存在的运单号时提示无记录]

### issue-h02 (issue, merged_multi_clause_distractor)

- result: PASS
- parent `st1` (设备指标采集与告警)
  - pre-label: 支持按区域采集传感器指标数据,指标超过阈值时触发告警通知 [crit: 告警产生后通知值班人员; 采集指标数据保存后可用于分析]
  - model: 支持按区域采集传感器指标数据,指标超过阈值时触发告警通知 [crit: 告警产生后通知值班人员; 采集指标数据保存后可用于分析]

### issue-h03 (issue, merged_paraphrase)

- result: PASS
- parent `st1` (患者预约挂号)
  - pre-label: 支持患者按科室预约挂号,可按医生排班筛选可预约时段 [crit: 预约成功后向患者发送通知]
  - model: 支持患者按科室预约挂号,可按医生排班筛选可预约时段 [crit: 预约成功后向患者发送通知]

### issue-h04 (issue, merged_issue_with_criteria)

- result: PASS
- parent `st1` (报表筛选与导出)
  - pre-label: 支持在报表页面按日期筛选数据,筛选后的数据可导出为表格文件 [crit: 导出文件只包含筛选日期范围内的数据; 未授权成员无法导出报表数据]
  - model: 支持在报表页面按日期筛选数据,筛选后的数据可导出为表格文件 [crit: 导出文件只包含筛选日期范围内的数据; 未授权成员无法导出报表数据]

### issue-h05 (issue, merged_bullet)

- result: PASS
- parent `st1` (车辆调度与司机通知)
  - pre-label: 支持按路线分配配送车辆,分配完成后向司机发送任务通知,支持按车辆查看当日配送进度 [crit: 车辆分配后司机收到任务通知]
  - model: 支持按路线分配配送车辆,分配完成后向司机发送任务通知,支持按车辆查看当日配送进度 [crit: 车辆分配后司机收到任务通知]

### issue-h06 (issue, merged_issue_with_criteria)

- result: PASS
- parent `st1` (固件升级任务)
  - pre-label: 支持远程下发固件升级任务,升级完成后重启设备并记录版本 [crit: 升级失败时恢复原有固件版本]
  - model: 支持远程下发固件升级任务,升级完成后重启设备并记录版本 [crit: 升级失败时恢复原有固件版本]

### issue-h07 (issue, merged_issue_with_criteria)

- result: PASS
- parent `st1` (指标订阅推送)
  - pre-label: 支持按日期生成分析报告,支持订阅看板指标并按周推送 [crit: 生成报告后自动发送给管理员]
  - model: 支持按日期生成分析报告,支持订阅看板指标并按周推送 [crit: 生成报告后自动发送给管理员]

### issue-h08 (issue, merged_paraphrase)

- result: PASS
- parent `st1` (复诊提醒发送)
  - pre-label: 支持按预约时间向患者发送复诊提醒,患者可回复确认复诊安排 [crit: 提醒发送后记录通知时间]
  - model: 支持按预约时间向患者发送复诊提醒,患者可回复确认复诊安排 [crit: 提醒发送后记录通知时间]

### issue-h09 (issue, merged_distractor)

- result: PASS
- parent `st1` (仓库入库与出库校验)
  - pre-label: 支持仓库管理员办理货物入库登记,出库时校验货物批次和数量 [crit: 入库货物批次缺省时禁止保存]
  - model: 支持仓库管理员办理货物入库登记,出库时校验货物批次和数量 [crit: 入库货物批次缺省时禁止保存]

### issue-h10 (issue, multi_parent_merged)

- result: PASS
- parent `st1` (运单查询)
  - pre-label: 支持按运单号查询包裹状态,查询结果展示最新签收记录 [crit: 查询不到运单时提示无记录]
  - model: 支持按运单号查询包裹状态,查询结果展示最新签收记录 [crit: 查询不到运单时提示无记录]
- parent `st2` (设备告警)
  - pre-label: 指标超过阈值时触发告警,告警产生后通知值班人员 [crit: 告警级别按阈值自动判定]
  - model: 指标超过阈值时触发告警,告警产生后通知值班人员 [crit: 告警级别按阈值自动判定]

### issue-h11 (issue, refusal_insufficient_input, refusal expected)

- result: PASS (refused)

### story-h01 (story, single)

- result: PASS
- parent `ep1` (运单查询)
  - pre-label: 支持按运单号查询包裹配送状态,可检索运单的实时配送轨迹 [crit: 输入无效运单号时返回错误提示]
  - model: 支持按运单号查询包裹配送状态,可检索运单的实时配送轨迹 [crit: 输入无效运单号时返回错误提示]

### story-h02 (story, multi_target)

- result: FAIL
- parent `ep1` (仓储作业与车辆调度)
  - pre-label: 支持仓库管理员办理货物入库,出库时校验货物批次和数量 [crit: 入库货物批次缺省时禁止保存] | 支持按路线分配配送车辆,调度司机执行配送任务 [crit: 车辆分配后通知司机接单]
  - model: 支持仓库管理员办理货物入库 | 出库时校验货物批次和数量 [crit: 入库货物批次缺省时禁止保存] | 支持按路线分配配送车辆 [crit: 车辆分配后通知司机接单] | 调度司机执行配送任务
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 1), (2, 3)]:got=[(0,), (1,), (2,), (3,)]; criteria-mismatch:ep1

### story-h03 (story, paraphrase_distractor)

- result: PASS
- parent `ep1` (设备监测告警)
  - pre-label: 支持按区域采集传感器指标,可收集各区域传感器的监测指标 [crit: 采集指标数据需去重后存储] | 指标超过阈值时触发告警,告警级别按阈值自动判定 [crit: 阈值告警产生后立即通知值班人员]
  - model: 支持按区域采集传感器指标,可收集各区域传感器的监测指标 [crit: 采集指标数据需去重后存储] | 指标超过阈值时触发告警,告警级别按阈值自动判定 [crit: 阈值告警产生后立即通知值班人员]

### story-h04 (story, multi_three_bullet)

- result: FAIL
- parent `ep1` (预约与排班管理)
  - pre-label: 支持患者按科室预约挂号,可按医生号源预约就诊时段 [crit: 预约成功后通知患者] | 支持按日期筛选医生排班,可按科室过滤可用排班 [crit: 筛选结果只显示当天的排班] | 支持医生为患者开具处方,处方需要校验患者过敏信息 [crit: 开具处方后同步记录到病历]
  - model: 支持患者按科室预约挂号 [crit: 预约成功后通知患者] | 支持按日期筛选医生排班 | 支持医生为患者开具处方 [crit: 开具处方后同步记录到病历] | 可按医生号源预约就诊时段 | 可按科室过滤可用排班 [crit: 筛选结果只显示当天的排班] | 处方需要校验患者过敏信息
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 3), (1, 4), (2, 5)]:got=[(0,), (1,), (2,), (3,), (4,), (5,)]; criteria-mismatch:ep1

### story-h05 (story, quota_alloc)

- result: PASS
- parent `ep1` (设备运维与告警)
  - pre-label: 支持按区域采集传感器指标数据,可按设备类型收集传感器监测指标,采集完成后存储指标数据 [crit: 采集指标数据保存后可用于分析]
  - model: 支持按区域采集传感器指标数据,可按设备类型收集传感器监测指标,采集完成后存储指标数据 [crit: 采集指标数据保存后可用于分析]

### story-h06 (story, multi_parent)

- result: FAIL
- parent `ep1` (运单查询)
  - pre-label: 支持按运单号查询包裹状态,可检索包裹实时物流轨迹 [crit: 查询不到运单时提示无记录]
  - model: 支持按运单号查询包裹状态 [crit: 查询不到运单时提示无记录] | 可检索包裹实时物流轨迹
  - deviation: grouping differs
- parent `ep2` (仓库出入库)
  - pre-label: 支持办理货物入库登记,出库时核对货物数量 [crit: 入库货物信息保存后立即可查] | 支持按批次盘点仓库货物 [crit: 盘点结果生成差异报告]
  - model: 支持办理货物入库登记,出库时核对货物数量 [crit: 入库货物信息保存后立即可查] | 支持按批次盘点仓库货物 [crit: 盘点结果生成差异报告]
- failures: grouping-mismatch:ep1:expected=[(0, 1)]:got=[(0,), (1,)]

### story-h07 (story, distractor)

- result: FAIL
- parent `ep1` (数据看板订阅)
  - pre-label: 支持按维度分析指标数据,可按区域统计数据指标 [crit: 分析结果按维度展示图表]
  - model: 支持按维度分析指标数据 [crit: 分析结果按维度展示图表] | 可按区域统计数据指标
  - deviation: grouping differs
- failures: grouping-mismatch:ep1:expected=[(1, 3)]:got=[(1,), (3,)]

### story-h08 (story, single_paraphrase)

- result: PASS
- parent `ep1` (患者复诊通知)
  - pre-label: 支持按预约时间向患者发送复诊提醒,可提醒患者按时复诊 [crit: 提醒发送后记录通知时间]
  - model: 支持按预约时间向患者发送复诊提醒,可提醒患者按时复诊 [crit: 提醒发送后记录通知时间]

### story-h09 (story, multi_shared_vocab)

- result: FAIL
- parent `ep1` (看板权限与协作)
  - pre-label: 支持管理员给成员分配看板权限,可邀请成员授予看板查看权限 [crit: 成员未授权时无法查看看板] | 支持按区域分析销售数据指标,可按区域统计指标数据 [crit: 指标数据按维度汇总展示]
  - model: 支持管理员给成员分配看板权限,可邀请成员授予看板查看权限 [crit: 成员未授权时无法查看看板] | 支持按区域分析销售数据指标 | 可按区域统计指标数据 [crit: 指标数据按维度汇总展示]
  - deviation: grouping differs
  - deviation: acceptance-clause assignment differs
- failures: grouping-mismatch:ep1:expected=[(0, 2), (1, 3)]:got=[(0, 2), (1,), (3,)]; criteria-mismatch:ep1

### story-h10 (story, bullet_multi)

- result: PASS
- parent `ep1` (物流调度与通知)
  - pre-label: 支持按路线分配配送车辆,可调度车辆执行当日配送 [crit: 配送车辆分配后立即生效] | 支持向司机发送任务通知,任务变更时提醒司机 [crit: 每次发送任务通知均记录日志]
  - model: 支持按路线分配配送车辆,可调度车辆执行当日配送 [crit: 配送车辆分配后立即生效] | 支持向司机发送任务通知,任务变更时提醒司机 [crit: 每次发送任务通知均记录日志]

### story-h11 (story, refusal_insufficient_input, refusal expected)

- result: PASS (refused)

## Deviation and failure summary

- `criteria-mismatch`: 6 occurrence(s)
- `grouping-mismatch`: 11 occurrence(s)

Failure pattern: clauses are classified correctly or nearly so, while the
pair head merges paraphrases that share a canonical action and object but
splits pairs whose wording swaps the action synonym or keeps only a loose
lexical/object overlap. Thresholds are tuned on the easier generated dev
distribution, which over-penalizes such loose pairs on hand-written text.

## Offline ablation (learned weights removed)

Ablations reuse the same held-out corpus, lexicons, feature code and
thresholds, and only zero out parts of the learned weight vector at
evaluation time. This isolates how much the learned weights contribute
over a no-weight controller:

- `zero-all`: all weights 0; clause score 0 is below the positive clause
  threshold, so the model refuses every sample instead of fabricating.
- `zero-clause-head`: learned clause target-likeness weights removed;
  clause selection collapses to refusal.
- `zero-pair-head`: learned pair same-target weights removed; all target
  clauses collapse into one cluster per parent, so only single-target
  samples can still match.

| mode | epic passed | story passed | issue passed | total passed / total |
|---|---|---|---|---|
| none | 4/10 (+refusal 1/1) | 5/10 (+refusal 1/1) | 10/10 (+refusal 1/1) | 22/33 |
| zero-all | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 3/33 |
| zero-clause-head | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 3/33 |
| zero-pair-head | 0/10 (+refusal 1/1) | 0/10 (+refusal 1/1) | 10/10 (+refusal 1/1) | 13/33 |

Interpretation: the learned weights are what lift the model above the
no-weight collapse; the exact per-example failures for each ablation mode
are in `ablation.json`.

## Explicit acceptance statement

- epic: 4/10 grouping samples match the pre-label grouping with no fabrication and correct acceptance assignment; this does NOT meet the "at least 9 of 10 per step" bar.
- story: 5/10 grouping samples match the pre-label grouping with no fabrication and correct acceptance assignment; this does NOT meet the "at least 9 of 10 per step" bar.
- issue: 10/10 grouping samples match the pre-label grouping with no fabrication and correct acceptance assignment; this meets the "at least 9 of 10 per step" bar.

Scope note: this is reference-model held-out evidence only. It does
not establish production qualification: the compiled module build,
double build digest, sandbox probe and repeated executions are a
separate follow-up.

