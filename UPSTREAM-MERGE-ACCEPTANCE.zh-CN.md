# 官方 04dfcbb71 合并与业务验收

验收日期为 2026-12-02（Asia/Shanghai）。交付分支为 `codex/merge-upstream-04dfcbb7`。各项检查的退出码、测试计数和产物 SHA-256 见 `bin/acceptance/upstream_merge/evidence/results.json`。

**本地业务验收通过。** 最终程序处理旧版生成的账号、权限、订单、活动、奖品、兑换码与用量日志后，12 类业务投影与旧版一致。最终 Go 全量测试退出 0，7054 个测试及子用例通过。85 个条件跳过项中的 84 项有真实数据库专项通过记录，余下的 `TestVLLMStatusLive` 需要在线 vLLM。容器镜像和外部服务的验证范围见第七节。

## 1. 固定输入、工作区保护与提交

| 项目 | 值 |
|---|---|
| 原工作区 | `F:\code\test\newapi--`，保留在 `main` |
| 交付工作树 | `F:\code\test\newapi--\.worktrees\upstream-04dfcbb7` |
| 本地 main / 回滚点 | `68344f62af966660fbb938f852e6353f0de09b22` |
| 获取的官方 upstream/main / 指定合并目标 | `04dfcbb7128982d78b63a2ecb15f6d20c7305f44` |
| 共同祖先 | `9a0be8750a6d736d9692535ed2cd68f8eec46529` |
| 两父合并提交 | `44cf813624c4f34689bf1733c1a8a41044954921`，第一父为本地回滚点，第二父为指定官方提交 |
| 已验收的代码提交 | `b61c19436f24ee049150bdfed5ce57f6e6746a62`。在该提交之上的验收提交只包含本报告和脱敏证据 |
| 嵌入生产前端的可执行程序 | `E:\.temp\newapi-merge-04dfcbb7\gateway-reviewed.exe`，SHA-256 `b6d5aed73013ab30f5e7aefff68bd5d503a6f75546509a26b6667d6da18ecef9` |
| 官方发布版 | rc.51 `c9c6da2786b6a0912215127e78e28fbc6650c85f`；rc.52 与目标 SHA 相同 |
| origin | `https://github.com/DanMuNaiZi/newapi--.git` |
| upstream | `https://github.com/QuantumNous/new-api.git`，不推送 |
| 原未跟踪文件 | `pelican-ride.html`，SHA-256 `267674271ceaf7481fbc60394c187bf32bc638d0b7c6025cde72f483d3ca739b` |

共同祖先后本地独有 55 个提交，官方独有 314 个。盘点的 529 个本地变动路径中，168 个在两端都有修改。预演的 87 个冲突路径逐一记录了三方 Git blob、合并结果和领域取舍，见 `merge-resolutions.json`。同时自动合并的路径也已纳入 `local-path-inventory.json`。恢复时可直接从本地回滚点建立工作树。合并提交以后的每组修复、测试和报告均可独立审阅。

## 2. 盘点依据与旧入口去向

在实际合并前建立的清单原件为 `bin/acceptance/upstream_merge/evidence/pre-merge-checklist.zh-CN.md`；历史盘点原件为同目录 `history-inventory.zh-CN.md`。两者记录的是当时状态，里面的“待执行”“页面被拒”等文字由本报告的后验结果接续，不把历史预期改写成通过证据。

重点核查了 `de534a210` 第一父 `aa23c3bb6`、第二父共同祖先，以及合并后的 `f60e81341`、`addb4516c`、`12e4c8fa5`、`2081127c0`、`28a409a04`、`9569ac2f6`、`68344f62a`。检查了两条备份谱系和抽奖、公共池/邀请、渠道错误、预览分支。旧备份 `09e4d04a0`、`da380c1d9` 与当前 main 无共同祖先，采用文件及行为对照，不伪造共同祖先或整支重放。

| 历史实现 | 当前去向与证明 |
|---|---|
| 旧抽奖页面、报名、开奖、历史与通知 | `/lotteries`、`/lotteries/admin`；原 `/api/lottery/*` 保留，任务 `lottery_schedule` 保留。旧活动与待领奖品继续处理，数据库矩阵和页面权限回归覆盖。 |
| 旧订阅兑换 UI | `/wallet` 使用 `parseRedemptionOutcome` 与 `useRedemption`；零额度的旧成功响应继续解释为订阅成功。真实旧码兑换和订阅列表实测。 |
| 旧公共资源池、推荐活动和排行页面 | `/public-pool`、`/public-pool/admin`、`/referral-campaigns`、`/referral-campaigns/admin`、`/usage-rankings`。贡献、审核、重试、任务终态与身份权限各有独立断言。 |
| `codex/preview-restore@b8521a706` 的浏览器会话限制 | 原 Root 预览入口保留；上游 PAT 路由注册体系中显式标记为 session，旧 PAT 和带 scope 的 PAT 均不能签发预览。 |
| 旧管理页按管理员数字等级判断 | 改为对应的资源读取权限；按钮分别检查 write/operate/sensitive_write。渠道、模型分区、用户、订阅、兑换码和抽奖的入口保留服务端授权。 |
| `service/tokenizer.go`、`token_estimator.go` | 上游提取至独立 `tokenkit`，主工程通过服务适配层调用；原图像/文本计数与计费回归、独立模块测试及构建验证。 |
| 旧单一 `access-token-card` / `use-access-token` | `/security` 中 `AccessTokensCard` 及登录会话管理替代，新增 scope、有效期和二次验证；历史令牌迁移规则保留，不能绕过本地权限或预览边界。 |
| `request-checks-section.tsx`、`service/sensitive.go` | 官方 `7b857f5a1` 将原提示词检查迁到全局 request-filter 实例。两个旧开关都开启时启用，词表保留忽略大小写语义。原设置地址跳转到 `/request-processing`。查看 `TestMigrateSensitiveWords`、`TestMigrateSensitiveWordsWithoutWords` 及 request-policies 的 settings 前端测试。 |
| 插件 API 文档和宿主能力拆分 | 上游 `pluginkit` 承接 API 文档/SDK，主工程宿主仍管鉴权、数据库和计费。保留全部本地控制台路径，插件不得占用。 |
| 旧 GHCR 工作流 | `docker-ghcr-main.yml` 先调用 `feature-recovery-validation.yml`，构建依赖验证，使用同一 `github.sha` 和 revision 标签。本次未推送、触发发布。 |

在 529 个本地变动路径中，唯一移除的旧文件为 `access-token-card.test.tsx`。其本地差异是请求参数的类型标注，实际令牌行为由新的 `access-tokens-card.test.tsx`、`access-token-create-dialog.test.tsx` 及服务端 scope、审计和旧令牌过渡测试承接。三个旧 GitHub 注册错误键迁到 API 的英语消息键及七语前端词条。原有角色和安全设置的显式分配仍由服务端返回。上次合并后恢复的排行身份、订阅兑换 UI、渠道统计、公共池和邀请/GitHub 限制都有运行证据。

## 3. 复用数据与实际对照

`scenario.py` 在旧程序上经 setup、管理接口、支付/订阅/抽奖接口生成账号和业务记录。使用两名 Root、原有管理员、两名受委派管理员、普通甲乙。第二名 Root 和空邀请码是闭库夹具的两项明确 SQL 调整，其余历史业务状态由正常入口产生；不把 SQL 植入当成完整用户流程。

封存的 `legacy-v3` 输入 SHA-256 为 `8d35685a875376f781a7183b170cf1b2a71d11a1004c5d1b276241fbcc9b0136`。旧版和升级版分别恢复文件副本；输入原件不写入。账号、可用码、密钥和原始数据库只保存在 `E:\.temp\newapi-merge-04dfcbb7\scenarios` 的私密夹具目录，不入 Git。制备流程在另一空库独立重建 76/76 通过。

原封存库的旧版 HTTP 检查为 198/198，升级版为 219/219。增加的 21 项逐次验证上游管理操作的二次认证。第二套数据由旧可执行程序创建 A→B 渠道映射，实际中继请求在本机受控上游得到一次成功、一次失败。另从成功记录复制一行，明确使用更早的平铺 JSON 字段和嵌套正文。两版均从 SHA-256 为 `578b678b01bbf7c065428264c6bcdb9802ed3cc2e193f710e750335ff8c6d6a6` 的同一闭库快照继续处理。该次制备中旧程序的退出等待触发兜底，随后 SQLite checkpoint、完整性检查和三条记录核查均通过。

扩展回放覆盖三种订阅奖、额度码改订阅码后的实际到账、委派渠道与报表权限的独立性、本人排行和邀请记录。旧版 275/275，最终版本 314/314，处理完的 12 类数据库投影逐类相等。Chromium 145.0.7632.6 和 Playwright 1.58.0 验证了真实登录、侧栏、用户行、钱包和日志详情。浏览器预览与委派权限 99/99，钱包兑换 23/23，模型日志 104/104。每条命名断言都可在证据目录的 `*-checks.jsonl` 中找到。

## 4. 业务逐项验收

表中 `Go` 是实际运行的 Go 用例，`前端` 是 Vitest/React Testing Library，`HTTP` 和 `浏览器` 是同源生产程序。用例断言包括数据变化，不能把编译或路由存在视为用户链路通过。精确执行及失败后复测记录见第五节与机器可读结果。

| 业务场景 | 合并前证据 | 合并后入口和结果 | 测试命令或操作步骤 | 状态 |
|---|---|---|---|---|
| Root 预览甲、再看乙和退出 | `addb4516c`；旧浏览器预览 19/19 | `/users` 行操作 → `/profile` → `/wallet`；目标 ID、横幅、邀请不同；退出回管理看板，self 为原 Root | `browser_scenario.py --subset both`；`TestUserPreviewReadOnlySessionBoundaries` | 通过 |
| 空邀请码账号只读访问邀请 | 封存甲的邀请码为 NULL | 预览邀请响应为空；闭库重读仍 NULL，余额、订阅和奖品不变 | HTTP preview 组；浏览器退出后的数据库投影 | 通过 |
| 预览拒绝写资料、领奖、兑换和安全入口 | 本地 GET 白名单和原测试 | 服务端拒绝；目标钱包、订阅和领奖状态不变 | 同名边界测试；HTTP preview；profile/wallet preview 前端用例 | 通过 |
| 普通管理员、PAT、另一 Root、过期/篡改凭据 | 预览分支和 service 测试 | 新旧 PAT 均不能签发或用于预览；另一操作者、过期或篡改被拒 | `TestUserPreviewTokenRejectsTamperingAndExpiry`、`TestUserPreviewTokenRejectsMalformedClaims`、真实注册路由的 access-token scope 测试 | 通过 |
| 预览退出、缓存恢复及审计 | 原 banner 和会话测试 | 缓存清理，原 Root 可继续访问；审计定位操作者/目标且不保存可用预览凭据 | `user-preview-banner.test.tsx`、HTTP/浏览器 self 回读、审计断言 | 通过 |
| 委派甲未授权→读取→写入→撤销 | `f72286ccd`；旧 UI 角色 5 入口原有缺口 | 菜单、直达页、创建按钮和 API 按授权；撤销后同一会话拒绝 | 浏览器 permissions 四阶段；HTTP grants 四阶段 | 通过 |
| 委派乙独立、原有管理员和普通用户 | 旧库显式允许及拒绝 | 调整甲不改变乙；原角色 10 显式拒绝仍生效，普通用户不得进管理页 | HTTP grants、重启复核、用户权限前端用例 | 通过 |
| 受委派者不能自我提权或调用 Root 操作 | Casbin 与角色分配历史 | 管理权限目录/分配校验拒绝；上游二次验证不代替 Root 权限 | `service/authz`、用户管理/access-token 定向用例；HTTP catalog 拒绝 | 通过 |
| 历史授权升级后连续重启 | 封存旧 Casbin 允许和拒绝 | 甲原有 lottery.read 保留、临时 redemption 权限撤销保留，乙不变 | `replay.py` 两次启动；原数据和策略摘要比较 | 通过 |
| 抽奖读/写/操作拆分 | 原 `lottery.read/write/operate`，基线管理页硬判角色 | `/lotteries/admin` 可按 read 进入；创建编辑需 write，开奖取消需 operate | `lotteries/-index.test.ts` 15 项；后端权限与 HTTP 读取/开奖用例 | 通过 |
| 全员/分组/用户范围、白名单仍需报名 | 原模型/控制器测试 | 详情和报名服务端均执行资格检查；白名单不自动加入 | `TestLotteryExplicitAllowListRequiresSelfJoin`、`TestLotteryGroupEligibility`、`TestGetLotteryPlansForSelfReturnsOnlyVisiblePlans` | 通过 |
| 发布配置、时间/上限/图标、权重与预设 | 抽奖产品计划、历史提交 | 管理创建保存配置；发布后按原规则限制编辑、可延期/取消；预设不能超数量 | `TestAdminCreateLotteryPlanPersistsPrizeAndAllowList`、`TestSetLotteryParticipantWeightRejectsInvalidValues`、`TestLotteryPresetCannotExceedPrizeQuantity` | 通过 |
| 报名/重复/退出/重报计数 | 旧待开奖活动、原参与测试 | 甲退出释放名额，重报仅一行有效参与；乙直达和报名均拒绝 | HTTP lottery；`TestLotteryLeaveReleasesParticipantSlot` | 通过 |
| 定时、满员、人工、空场及取消 | `003fda935`、`394fc548a`、旧活动 | 任务仍注册，按条件开奖；同场不重复、预设有效、空场结束、取消不发奖 | `TestProcessLotteryScheduleOpensAndDrawsDuePlans`、`TestLotteryJoiningMaximumParticipantsDrawsImmediately`、`TestLotteryDrawHonorsPresetPrizeAndNoRepeatWinner`、`TestLotteryDrawRecordsEmptyCompletion` | 通过 |
| 额度/订阅 × 自动/自领/发码 | 原奖励域与跨库夹具 | 自动发和本人领只授予一次；发码奖不能再直接领，码只兑一次；订阅奖励不受普通购买上限阻挡 | `lottery_payout_guards`；`TestLotteryAutoQuotaPrizeIsFulfilledAfterDraw`、`TestLotterySelfClaimPrizeCreditsQuotaOnce`、订阅快照用例 | 通过 |
| 旧待领奖品和待开奖活动 | 封存甲 pending、乙发码、旧 open 活动 | 甲 +3456，乙码 +4567；旧活动能退重报和开奖，重复任务/点击不增加第二份权益 | HTTP lottery；`baseline_snapshots`；数据库余额/结果/权益投影 | 通过 |
| 历史分页、奖品/中奖人、通知已读、码归属 | 原历史/通知恢复提交 | 页面原入口和分页 API 保留；他人看公开结果也拿不到中奖人的可用码 | `TestLotterySelfHistoryPagesPreserveClaimsAndOnlyMarkVisibleNotifications`、`TestLotteryHistoryPaginationOrdersTiesAndClampsLimits`、`TestLotterySelfResultsExposeOnlyOwnRedemptionCode` | 通过 |
| USD/CNY/quota 换算及奖品快照 | `0cab27abf`、`9569ac2f6` | 额度换算、安全边界及完整快照保留；不重新按当前汇率/配置改历史奖品 | `TestNormalizeLotteryPrizeRequestConvertsSupportedRewardUnits`、同文件非法/非有限值用例、`TestLotteryDrawStoresCompletePrizeSnapshot` | 通过 |
| 旧订阅码：3 天4321，现套餐9999 | 旧程序发码后修改套餐；已有一次普通购买 | `/wallet` 兑换：来源 redemption、实例 +1、钱包 +0、时长259200秒、总额4321；普通购买仍报上限 | HTTP subscription_code；旧/新真实浏览器 wallet；`redemption_snapshot` | 通过 |
| 旧额度为0的订阅成功响应 | `f60e81341` 和 redemption-result 原断言 | 显示订阅成功并刷新列表；不会显示“充值0”为失败 | `redemption-result.test.ts`；浏览器兑换后查到新增实例 | 通过 |
| 历史额度码/缺奖励字段的旧码 | 原兑换域兼容及旧额度码 | 钱包只 +2345，订阅不增；重复拒绝 | HTTP subscription_code；`TestRedeemCreditsQuotaExactlyOnce`、旧数据夹具 | 通过 |
| 管理员将额度码改为订阅码 | 原控制器回归 | 管理员将额度为 811 的码改为订阅码并保存，实际兑换新增一份 9999 订阅，钱包增量为 0 | `replay.py --extended` 的 subscription_awards 组，`TestUpdateRedemptionSnapshotsSubscriptionReward` | 通过 |
| 已使用/过期/无效码、并发与发放失败 | 原兑换测试与事务约束 | 两个用户同时争同一码只有一人入账，使用人正确。无效套餐快照回滚，状态、使用人、使用时间、钱包和订阅均核对。奖励类型为空或 NULL 的旧码只加钱包 | 三种主库新库及升级库的 `TestAuditDatabaseMatrix/.../redemption_legacy_atomicity`，`TestRedeemConcurrentSingleSuccess` | 通过 |
| 日志读取和真实模型独立授权 | `766b17b81`、`eede30829`、`5db790248` | 仅 usage_log.read 可开日志但看不到 B；`usage_log.actual_model_view`/Root 可取 B，撤销后同条日志重新脱敏 | `TestGetAllLogsHidesMappedUpstreamModelWithoutActualModelPermission`、前端 usage-logs access/model-badge | 通过 |
| A→B 成功、失败和旧格式日志 | 受控 HTTP/WS 上游、旧 admin_info/平铺字段 | 原请求名 A 保留；受限列表/导出/嵌套错误不含 B；授权诊断仍保留 B，原日志不改写 | `TestProcessChannelErrorRecordsRequestedModelAndMasksMappedUpstream`、`TestMappedModelInStructuredLogResponses`、NDJSON 回归 | 通过 |
| 失败任务、SSE、WebSocket | 原失败脱敏规则、上游 Sora 契约 | 脱敏模型、凭据、原始正文；保留公开视频字段、零/false/null、计费事实和授权诊断 | `TestTaskFailureProjectionsProtectModelAndSecretsWithoutMutatingTask`、`TestTaskAdaptorPreservesSoraVideoResponseFields`、Responses SSE/WS 用例 | 通过 |
| 公共池仅查本人贡献、审核快照、失败重试 | `229b28fe8`、`2081127c0`、旧矩阵 | 提交身份取当前用户，修改配置不改变旧奖励；失败后按旧快照只补一次 | `TestPublicPoolContributionsStayScopedToTheirOwner`、`TestCreatePublicPoolContributionUsesAuthenticatedUserIdentity`、`public_pool_reward_retry`、前端 admin-actions | 通过 |
| 邀请双方部分失败/人工审核/上限 | 分支 `318d2ecb4` 和 `9569ac2f6` | 成功方不重发，只补失败方；审核人和决定保留，数量上限不重复占用 | `referral_reward_retry_and_limit`、referral admin-interactions/review-decisions | 通过 |
| 公共池资源、未结算任务及最终实扣发奖 | 本地 ResourceQuota 与任务终态要求 | 免费资源与实扣分账；失败/未终态任务不触发邀请，退款后按净额汇总 | `task_referral_final_charge`、`task_resource_settlement`、`TestTaskReferralQualificationRequiresFinalSuccessfulCharge` | 通过 |
| 人工微信旧余额/订阅单确认、重复和过期 | 旧程序生成的 pending 两类订单 | `/manual-payments` 及原 API 保留；余额只 +5000000，订阅只 +1，过期不增权益 | HTTP manual_wechat；`TestAdminManualWechatTopUpCompleteAndExpire`、`TestAdminManualWechatSubscriptionCompleteAndExpire`、前端两类测试 | 通过 |
| 个人订阅优先级覆盖套餐、重置后恢复 | `f72286ccd`、`7629b1495` | 原订阅页排序和 API 保留，实际预扣记录选中正确实例；重置用例不再依赖前一用例建表 | `TestPreConsumeUserSubscriptionPrefersUserPriority`、`TestPreConsumeUserSubscriptionUsesPlanPriorityBeforeExpiry`、`TestResetUserSubscriptionConsumePriorityRestoresPlanPriority`、consume-priority 前端 | 通过 |
| 排行本人名次、他人脱敏和授权身份 | `f60e81341`、原 service/model 用例 | `/usage-rankings` 自己名次与稳定排序保留，UserRead 决定身份可见 | `TestBuildUsageRankingsResponseShowsIdentityOnlyWhenAuthorized`、`TestBuildUsageRankingsResponseUsesStableTieOrderAndKeepsSelfRank`、原聚合测试 | 通过 |
| 渠道统计、报表权限、资源与实扣 | `12e4c8fa5`、`81aa49598` | `/channels` → Usage report、`/dashboard/*` 原入口；资源、实扣、退款和免费用量各自对账 | `TestRecoveredChannelUsageSeparateDatabaseMatrix`、`channel_errors_and_usage`、authz/report 和渠道行按钮前端 | 通过 |
| 同一批记录下委派甲读渠道、乙读报表 | 旧程序的同一渠道已产生成功、错误、旧格式日志。权限来自 Root 的管理操作 | 甲可看用量汇总，报表请求被拒。乙可读报表，渠道请求被拒。撤销甲的渠道读权后，乙仍能读报表。三条原始记录的资源、实扣与覆盖缺失指示和汇总相符 | `replay.py --extended` 的 reports_invites 组 | 通过 |
| Root 查看两个目标实际不同的邀请历史 | 旧/新相同脚本经注册入口为乙产生一条邀请事件，甲为空 | 分别签发预览并读 `/api/referral-campaign/self`，服务端返回与本人相同的 0 条、1 条记录 | 同组 `Root sees exactly the target invitation events` 两行 | 通过 |
| 受限日志页与更早的嵌套错误字段 | 旧浏览器 63 项中 3 项失败。甲、只读委派、撤权后的委派读取历史行时，原始 API 包含 B | 交付页面复用的列表响应按角色投影。逐条打开三种记录的详情，获权者在界面看到 A 与 B，受限者只看到允许的内容。显式撤销原管理员的全局读权后转入本人记录 | `model_logs.py` 制备，`browser_scenario.py --subset model-logs` 真实 Chromium/网络检查 | 通过 |
| 旧嵌入预览、通配 CORS 与用户自定义图标 | `d3cae7171`、`6d36d8042`、`9569ac2f6` | 内联/同源可执行 frame 隔离，外部应用保留所需 sandbox 权限。通配 CORS 响应保留原凭据限制，奖品及资源图标保留 HTTP(S) 验证 | `iframe-sandbox.test.tsx`、`TestCORSDoesNotAdvertiseCredentialsWithWildcardOrigin`、`TestValidateImageURL` | 通过 |
| 旧配置侧栏、独立审计开关、配置导航、请求去重 | 原 sidebar-config 与 server-error-notifications 测试 | 旧配置可进入安全设置。用量与审计可分别显示。预览后同一路径取目标数据，计价失败通知按请求去重 | `sidebar-config.test.tsx`、`use-sidebar-config.test.ts`、`server-error-notifications.test.ts` | 通过 |
| GitHub 年龄、白名单、已绑定登录、OAuth 会话 | `f8c99ea3a`、`28a409a04`、`9569ac2f6` | 年龄不足拒绝、白名单豁免、已绑定账号走登录；回调绑定会话和旧账号迁移证据要求保留 | `TestGitHubRegistrationGateAndBoundLogin` 四场景、`TestOAuthLoginLegacyGitHubBindingRequiresAccountEvidence`、`TestGenerateOAuthCodeBindsFlowToAuthenticatedSession`、github-whitelist 前端 | 通过（外部 GitHub 边界使用受控 provider） |
| 已有渠道默认与单条错误规则 | `22b31c2fe`、`aa23c3bb6`、`72ffd6c12` | 原规则保存、聚合和覆盖优先级生效；默认 generic、显式 original/custom 按规则；本地插件拒绝不套上游故障策略 | `TestChannelErrorDisplayRuleSurvivesAggregationAndCanBeFiltered`、`TestResponsesWebSocketTransportErrorsApplyChannelPolicy`、channel-error-display 前端 | 通过 |
| 本地镜像发布前验证流程 | `0c6ea31d5`、`9569ac2f6`，现有 YAML | 仍须 verification 后构建同一提交；独立三模块和 Bun 版本已更新到合并后的配置 | 检查 workflow needs/ref/revision；本地实际构建和测试见下节 | 通过（工作流结构）；远端 CI/镜像发布未验证 |
| 发布检查中的 WebSocket 依赖 | 原 main 与官方目标都固定 v1.5.3。原 main 的 `govulncheck ./...` 退出 3，命中 GO-2026-6278 | 单独提交 `b61c19436` 使用项目官方修复版本 `v1.5.4-0.20240701034025-d67f41855da4`。最终扫描退出 0，报告 0 个可达告警。两处包级和一处模块级记录没有检测到可达调用 | Go 校验和服务验证，160 个含子用例的中继/控制器/WebSocket 检查。公告可在 Go 漏洞库按编号检索 | 通过 |

## 5. 构建、数据库和复测证据

工具链为 Go 1.26.11、Bun 1.4.4。三个独立模块均在 `GOWORK=off` 下通过各自的测试和构建。前端冻结安装保留锁文件，类型检查 1608 个文件通过。受影响回归 75 文件 784 项、独立渠道权限 7 项，最终日志专项 25 文件 462 项，旧设置和迁移入口 12 文件 156 项均通过。各组有交集。lint、保护版权头的 format 检查及生产构建均退出 0。

实际数据库查询版本：SQLite **3.50.4**；MySQL **5.7.44**；PostgreSQL **18.3**；独立 ClickHouse **25.8.10.7**。Python 的只读核查连接使用 SQLite 3.45.3，不能用它替代 Go 程序的运行版本。没有声称实测 PostgreSQL 9.6；本次不引入依赖该版本以上特性的定制 SQL。

启动矩阵为 fresh、官方 rc.51、官方 rc.52、本地68344f62a 四种来源 × 七种布局：SQLite/MySQL/PostgreSQL 共库、MySQL主/SQLite日志、SQLite主/MySQL日志、SQLite主/PostgreSQL日志、SQLite主/ClickHouse日志。来源21份来自真实旧程序并封存。每条路径两次独立启动和正常退出；比较原列的历史行摘要、表结构、索引、约束和唯一性。最终交付程序的完整记录见 `migration-verdict.json`。独立日志库还验证列表、分页、导出和 NULL/零/非零资源量。

ClickHouse 在 TTL=30 天的二次启动重复执行 `ADD COLUMN IF NOT EXISTS resource_quota` 和 `MODIFY TTL`，基线已有。数据和目录不变；报告的是幂等结果，不声称没有 DDL。新增可空整数适配不改表结构或字段类型。Windows 曾在 HTTP 刚可用而信号处理尚未注册时收到 Ctrl+C，最终程序把退出信号注册提前至监听之前，再复跑迁移验证。

Go 全量和各轮修复复测须一起审查。首轮全量暴露的测试夹具问题均保留原始失败证据，补齐真实前置条件后重跑相同用例；未通过移除断言、忽略错误、排除失败测试或扩大业务权限来通过。最终结果文件列出全量的实际退出码、所有失败顶层用例及复测覆盖，不用通过的子项计数替代整包结果。原 SQLite 退款测试的20秒截止窗口在慢盘下先于退款落库结束，改为已观察的流水时间，仍断言同请求三笔流水、净资源/实扣为零和原钱包恢复。

关键命令（数据库 DSN 只从本机私密环境载入；在自己的隔离库中设置 `AUDIT_*`、`TEST_*`、`TEST_FIXED_*`、`TEST_PERF_*`；不要指向业务库）：

```powershell
$work = 'F:\code\test\newapi--\.worktrees\upstream-04dfcbb7'
$artifacts = 'E:\.temp\newapi-merge-04dfcbb7'
Set-Location -LiteralPath $work
. "$artifacts\env.ps1"
. "$artifacts\db\matrix-env.ps1"
go test -mod=readonly -count=1 -timeout 120m -json ./...
go test -mod=readonly -count=1 -run '^TestAuditDatabaseMatrix$' ./controller
go test -mod=readonly -count=1 -run '^(TestIndependentAuditLogStores|TestRecoveredChannelUsageSeparateDatabaseMatrix|TestLogExportDatabaseMatrix)$' ./controller
go build -mod=readonly ./...
$env:GOWORK = 'off'
foreach ($moduleName in 'relaykit','tokenkit','pluginkit') {
    Push-Location -LiteralPath $moduleName
    try {
        go test -mod=readonly -count=1 ./...
        go build -mod=readonly ./...
    } finally { Pop-Location }
}
Set-Location -LiteralPath (Join-Path $work 'web')
bun install --frozen-lockfile
bun check -b
bun run lint
bun run format:check
bun run test --pool=forks --maxWorkers=1 --no-file-parallelism src/features/usage-logs
bun run build
```

真实 HTTP/浏览器脚本在 `bin/acceptance/upstream_merge`，Python 依赖 requests、playwright。所有私密夹具位于 `NEW_API_ACCEPTANCE_DIR` 下，每轮使用新目录名。`scenario.py seed --exe <旧版程序> --name <新名称>` 可生成基础夹具，`model_logs.py --baseline-exe <旧版程序> --fixture <基础夹具> --name <新名称>` 可生成含实际渠道日志的扩展夹具。

```powershell
$env:NEW_API_ACCEPTANCE_DIR = "$artifacts\scenarios"
Set-Location -LiteralPath $work
$app = "$artifacts\gateway-reviewed.exe"
python -B bin/acceptance/upstream_merge/replay.py --kind upgrade --extended --name review-http-01 --exe $app --fixture "$artifacts\scenarios\frozen-model-02"
python -B bin/acceptance/upstream_merge/browser_scenario.py --kind upgrade --name review-browser-01 --exe $app --fixture "$artifacts\scenarios\legacy-v3"
python -B bin/acceptance/upstream_merge/browser_scenario.py --kind upgrade --subset wallet --name review-wallet-01 --exe $app --fixture "$artifacts\scenarios\legacy-v3"
python -B bin/acceptance/upstream_merge/browser_scenario.py --kind upgrade --subset model-logs --name review-model-01 --exe $app --fixture "$artifacts\scenarios\frozen-model-02"
python -B bin/acceptance/upstream_merge/compare.py --old extended-baseline-01 --new review-http-01 --out review-comparison-01.json
Set-Location -LiteralPath "$artifacts\db"
. .\matrix-env.ps1
python -B migration-longwait.py candidate --run review_01 --origins fresh,rc51,rc52,baseline --layouts sqlite,mysql,postgres,split_sqlite,split_mysql,split_postgres,split_clickhouse --binary $app --sources origins1,missing51mysql,missing52sqlite,ch_sources_1 --jobs 2
```

## 6. 冲突取舍与验证边界

沿用上游模块提取、路由注册、插件和新安全验证机制，合并本地业务语义。权限继续按资源/动作及逐用户覆盖，不能用默认角色重置已有显式分配。订阅码和抽奖保留发行时快照、幂等来源和历史字段；公共池和邀请保留终态实扣、资源分账和单方重试语义。NDJSON导出、HTTP/SSE/WS及视频插件对同一模型隐私使用一致投影，原始诊断和用量不被公开视图改写。token结算在返回下一次认证前更新缓存，数据库失败补偿命中的缓存。

前端复用了 `SectionPageLayout`、现有表格、按钮、确认框和业务对话框；新增 `ManagedResourcePage` 只负责动态授权/预览开始时卸载管理内容，弥补 `beforeLoad` 仅在导航时检查的能力缺口，不新增重复通用 UI。模型分区独立检查 model/vendor/deployment 的读取权限；渠道敏感写与普通写、操作分开。

认证参考 OWASP **ASVS 5.0.0** 的认证/会话/授权相关章节及 Authentication、Session Management、Authorization Cheat Sheets。适用控制是服务端每次鉴权、有效会话及归属、默认拒绝、凭据过期/篡改/撤销、敏感操作二次验证、防回放和无凭据审计；证据为相关服务端回归与真实页面/HTTP。未逐条评估整站ASVS，不作整站合规声明。外部 GitHub、微信收款、中奖通知供应商和远端镜像发布未进行真实外部操作；供应商边界用受控实现，人工微信确认是项目现有人工流程。

| 本次适用的 ASVS 5.0.0 控制 | 实测映射 |
|---|---|
| V7.2.1、V7.4.1 | 预览/PAT/浏览器身份由后端校验；过期、撤销及退出后的凭据拒绝回归。 |
| V7.5.3 | 用户管理保存触发安全证明；没有证明不写权限，证明须与目标及操作绑定。 |
| V8.2.1、V8.2.2、V8.2.3 | 分别覆盖资源动作、本人贡献/奖码归属、真实模型字段。 |
| V8.3.1、V8.3.2 | 直接请求后端仍校验权限；相同会话撤销后立即拒绝，UI同步失去入口。 |

参考原文（2026-12-02核查）：[ASVS 5.0.0 V7](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x16-V7-Session-Management.md)、[V8](https://github.com/OWASP/ASVS/blob/v5.0.0/5.0/en/0x17-V8-Authorization.md)、[Authentication Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html)、[Session Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[Authorization Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。

## 7. 复测与本地验证范围

| 首次观察 | 处理与最终结果 |
|---|---|
| 未授予/已撤销权限的管理员仍由角色数字决定可见页面，预览入口与管理页重定向竞争 | 管理页、操作按钮和日志作用域改读有效授权。原 Root 预览、旧管理员显式允许/拒绝、两名委派管理员及日志真实页面分别复测通过。 |
| 三次受限读取可从历史日志嵌套字段获得 B | 修复嵌套投影，保留有权限者排障所需的 B。最终生产浏览器逐条核对成功、失败和历史行，104/104 通过。 |
| 原 main 的 ClickHouse 写入在资源用量为空或为 `*int` 时失败 | 修复 ClickHouse 批量参数适配，四种日志库均实际写入并区分 NULL、零与非零，列表、导出和覆盖率断言通过。 |
| 全量首轮有夹具缺表、已过渡的 PAT、缺少设置权限、GitHub 非数字身份及控制器包超时 | 为上游用例补齐对应表、符合产品规则的账号和真实 scoped PAT。原操作、审计和账务断言全部保留。 |
| 流式收尾遇到机器负载时，测试客户端先于错误入库和结算停止等待，上一测试的流水随后进入下一夹具 | 应用测试仍设置一秒空闲超时。测试客户端等待最终帧与处理器收尾，再释放数据库。额外检查已提交日志的 timeout 原因、扣费和健康计数。三个中断场景连续复跑两次通过。 |
| 最终矩阵第一批 fresh/PostgreSQL 在打开隔离库时连接超时 | 同一可执行程序在全新隔离库上独立复跑，完整两次启动、历史行/目录和唯一性检查通过。最终 28/28 条的逐条回执见 `migration-verdict.json`。 |
| 最终程序首次浏览器预览/委派测试在登录页点击超时 | 同一程序、封存数据和断言在新工作副本复跑 99/99 通过。 |
| Docker 镜像与外部供应商 | Windows 及本次审计 WSL 环境未提供可用的 Docker/Buildx。镜像实际构建、远端 CI、GHCR digest、在线 vLLM、真实 GitHub OAuth 和外部通知投递列为未验证。人工微信下单、确认、过期和实际权益已经本地验收。 |

审查分支完整历史可运行 `git log --first-parent --reverse 68344f62a..codex/merge-upstream-04dfcbb7`。验收材料提交和被测代码提交的差异可运行 `git diff --stat b61c19436..codex/merge-upstream-04dfcbb7`。证据目录包含合并前清单、全部本地路径去向、87 个冲突的 Git 对象、数据库迁移回执、脱敏 HTTP/浏览器检查及截图。
