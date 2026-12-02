# 2026-11-30 合并前验收清单

基线 `68344f62af966660fbb938f852e6353f0de09b22`，目标 `04dfcbb7128982d78b63a2ecb15f6d20c7305f44`，祖先 `9a0be8750a6d736d9692535ed2cd68f8eec46529`。副本独立运行。全流程保留请求标识、状态和数据库前后值，凭据不入报告。每个子场景分别判定。

| 角色与条件 | 入口和动作 | 界面或 API 预期 | 数据库预期 | 控制用例 |
|---|---|---|---|---|
| Root R1，两个余额及抽奖/邀请不同的普通用户 A/B | 用户行预览 A，再打开抽奖/邀请，切换 B、退出、过期 | 身份、列表、返回页、缓存均符合当前会话 | 空邀请码仍空，审计能关联 R1 和目标 | TestUserPreviewReadOnlySessionBoundaries；生产 UI 与原始响应 |
| 预览中的 R1、委派管理员、原有管理员、个人令牌或另一名 Root | 资料、兑换、领奖、安全设置 | 服务端按既有边界拒绝 | 钱包、订阅、中奖状态及审计敏感值核对 | 预览测试、HTTP 会话副本 |
| Root、原有管理员、委派甲乙、普通用户 | 用户管理中对甲撤销全部、授予渠道读、增加操作、撤销，乙只读报表；重启旧授权 | 菜单、按钮、直达和 API 随授权变化；本人无法更改授权或调用 Root 操作 | 历史 Casbin 显式允许和显式拒绝持久，乙不受影响 | TestAuthorizedAdminRequiresExplicitPermission、TestSetUserPermissionsStoresOnlyOverrides、用户权限交互 |
| 已授权的受委派管理员 | 抽奖管理页，分别设置读取、写入、操作 | 页面/按钮按对应动作，后端同规则 | 只读无写入，操作只处理相应活动 | 基线已知页面角色门槛；恢复后新增行为回归 |
| 管理端三种参与范围、普通甲乙及不合资格用户 | 创建、发布、直达详情、报名、重复报名、退出重报 | 可见范围、时间、剩余名额、白名单需报名 | 参与行唯一、人数正确 | TestLotteryExplicitAllowListRequiresSelfJoin、TestLotteryGroupEligibility、TestLotteryLeaveReleasesParticipantSlot |
| 到期/满员/空场/取消，管理员手动开奖 | 系统任务、触发满员、管理开奖；预设奖、权重 | 结果显示用户与奖项，空场终止、取消不发奖 | 同场不重复，旧活动保留 | TestProcessLotteryScheduleOpensAndDrawsDuePlans、TestLotteryDrawHonorsPresetPrizeAndNoRepeatWinner |
| 中奖者、非中奖者，额度及订阅两类奖品 | 自动发、本人领、发码；重跑、重复领、重复兑；历史分页及已读 | 状态、名称、个人待领、通知已读；他人看不到可用码 | 同一奖只改变一次权益，发码奖不能直接领取 | TestLottery*、TestAuditDatabaseMatrix 旧数据、同源待领奖副本 |
| 管理员以 USD/CNY/额度配置奖品 | 奖品编辑器、开奖、审计 | 展示输入单位、换算与权重 | 锁定换算后的额度及对应快照 | TestNormalizeLotteryPrizeRequest* |
| 达到购买上限用户，原订阅3天4321、发码后改9999 | 钱包兑换、查询订阅 | 订阅成功，包括旧 data 为 0 的成功响应 | source=redemption，实例+1，钱包+0，使用旧快照 | TestRedeemSubscriptionCreatesEarnedInstanceDespitePurchaseLimit、redemption-result、同源历史码 |
| 普通甲乙，额度码/缺字段旧码/管理员改码 | 兑换、并发争用、过期/无效、发放失败 | 存量额度响应兼容；同码只一人成功 | 额度仅加钱包，失败无使用人及权益变动 | TestRedeemConcurrentSingleSuccess、TestUpdateRedemptionSnapshotsSubscriptionReward 等 |
| 普通用户、日志读取、专属授权、Root | 映射 A→B 的成功/失败、历史日志、任务、流和 WebSocket，撤销后重读 | 原始嵌套字段和页面按专属权限展示 B，错误脱敏 | 原始管理诊断可用 | TestGetAllLogsHidesMappedUpstreamModelWithoutActualModelPermission、TestResponsesWebSocket*、relay model visibility |
| 公共池贡献者、审核员、邀请双方 | 贡献列表、提交、审核，改奖励后发，失败重试，人工邀请审核、任务终态 | 本人范围、审核决定、部分失败可恢复 | 双方只补失败方、发放提交快照，只按已结算实扣触发 | TestAuditDatabaseMatrix、公池及邀请测试 |
| 余额和订阅用户、人工收款管理员 | 钱包及订阅创建待付，后台确认、重复确认或过期 | 订单状态与个人/后台列表一致 | 对旧待付订单，充值/订阅权益只到账一次 | TestAdminManualWechat*、TestAuditDatabaseMatrix |
| 用户有两个有效订阅，个人顺序与套餐相反 | 订阅页排序、实际预扣、重置、再次预扣 | 选中实例随优先级切换 | 预扣记录及实例额度反映同一实例 | TestPreConsumeUserSubscription*、TestResetUserSubscriptionConsumePriorityRestoresPlanPriority |
| 普通用户、授权查看身份者、只读报表管理员 | 用量排行、渠道详情趋势、数据报表 | 本人身份与排名、他人隐私，资源用量/实际扣费独立 | 同批日志含免费、退款、未结算；不重复计数 | TestBuildUsageRankings*、TestRecoveredChannelUsageSeparateDatabaseMatrix |
| 新/已绑定 GitHub 账号、白名单、OAuth 回调 | 注册及登录、绑定回调 | 新号达龄或豁免，已绑定按登录流程 | 身份链接/年龄/豁免和回调会话正确 | OAuth 流程与白名单回归 |
| 管理员设置渠道默认及单条错误规则，普通用户调用 | 渠道错误面板、HTTP、SSE、WS | 规则优先级和安全诊断正确 | 已存旧规则继续生效 | TestUpdateChannelErrorDisplay*、TestResponsesWebSocketTransportErrorsApplyChannelPolicy |
| 项目维护者 | 验证工作流及本地镜像发布门槛 | 必须从通过门槛的同一提交构建 | 无业务库修改 | workflow 调用与构建标记审阅 |
