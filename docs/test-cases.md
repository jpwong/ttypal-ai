# 自动化测试用例

所有用例都是 Go 测试，运行方式：

```bash
make test      # go vet ./... + go test ./...
make test-race # 竞态检测
```

测试按包组织，与实现一一对应。新增用例放在对应包的 `_test.go` 中，并在本文档补一行说明。

## internal/logging

控制台日志的时间戳、轮转和并发写入。

| 用例 | 说明 |
|---|---|
| `TestWriterTimestampsEachLine` | 每行开头写入时间戳，`\r\n` 和空行处理正确 |
| `TestWriterContinuesPartialLine` | 跨多次 Write 的同一行只写一次时间戳 |
| `TestWriterRawMode` | 关闭时间戳后字节完全不变（SO/SI 等） |
| `TestWriterAppendsWithoutGlue` | 进程重启后追加不会把时间戳粘到上一行 |
| `TestWriterRotatesAndPrunes` | 超过大小阈值后归档，只保留 `MaxFiles` 份 |
| `TestRotationKeepsUniqueArchives` | 同一时间戳的多次轮转不覆盖已有归档；`MaxFiles=0` 全部保留 |
| `TestWriterConcurrent` | 16 个 goroutine 并发写入不丢行、不交错 |
| `TestOpenRequiresName` | 空 session 名直接报错 |

## internal/ringbuf

RX 历史环和回放区间计算。

| 用例 | 说明 |
|---|---|
| `TestWriteAndSnapshot` | 写入/快照返回的字节与序号一致 |
| `TestOverflowDropsOldest` | 溢出丢弃最旧字节并累计 lost |
| `TestWriteLargerThanBuffer` | 单次写入大于缓冲区时只保留尾部 |
| `TestExactFillThenPartialOverwrite` | 恰好填满后再覆盖的边界 |
| `TestZeroSizedRing` | 关闭历史时序号仍递增 |
| `TestPlanReplay` / `TestPlanReplayEmptyRing` | 回放起止区间正确 |
| `TestRandomWritesMatchModel` | 随机写入与参考模型逐步对比 |

## internal/session

本地会话 hub：fan-out、回放、日志和 gap 标记。

| 用例 | 说明 |
|---|---|
| `TestLiveAndReplay` | 先回放历史，再接收实时事件 |
| `TestGapOnOverflow` | 环形缓冲区溢出产生 GAP |
| `TestSlowSubscriberGap` | 慢消费者丢事件时报告丢失字节 |
| `TestLogWriterReceivesRawBytes` | 日志写入器收到原始 RX 字节 |
| `TestLogGetsGapMarkerOnRingOverflow` | 日志中出现 `[ttypal] gap` 标记 |
| `TestReplayIsQueuedBeforeAnyLiveEvent` | 回放事件先于实时事件 |
| `TestUpdatesFanOutWakesBothConsumers` | raw console 和 bridge 都被唤醒 |
| `TestRunFlushesTailOnShutdown` | 退出前不丢尾部数据 |

## internal/protocol

远程串口帧格式。

| 用例 | 说明 |
|---|---|
| `TestFrameRoundTrip` | 各类帧编码/解码一致 |
| `TestReadFrameHandlesPartialReads` | 分片读取仍能还原完整帧 |
| `TestReadFrameRejectsOversize` | 超过 65536 字节的 payload 被拒绝 |
| `TestDataPayloadRoundTrip` | DATA 的 `seq:u64 + bytes` 布局 |
| `TestJSONFrame` | 控制帧 JSON 负载 |

## internal/serial / internal/pump

串口选择和读写循环。

| 用例 | 说明 |
|---|---|
| `TestSelectExplicitPortBypassesEnumeration` | 显式端口不触发枚举 |
| `TestSelectAutoSingleUSB` / `TestSelectAutoFilters` | auto 选择与 VID/PID/序列号过滤 |
| `TestSelectAutoAmbiguous` | 多个匹配时报歧义而不是随便选 |
| `TestValidateFramingRejectsSilentCoercion` | 非法的数据位/校验/停止位报错 |
| `TestPumpReadsAcrossReconnect` | 重新打开后继续读取 |
| `TestPumpRetriesOpenErrors` | 打开失败按退避重试 |
| `TestPumpGivesUpAfterMaxReopenAttempts` | 连续 5 次打开失败后返回 `ErrReopenExhausted` |
| `TestPumpReopenAttemptsResetAfterSuccessfulOpen` | 成功打开后重置重试预算 |
| `TestPumpReadTimeoutsDoNotReopen` | 空闲超时不触发重连 |
| `TestWriteIsNeverRacedByClose` | 关闭与写入不竞态 |

## internal/api

本地 JSON 控制 API 和会话发现。

| 用例 | 说明 |
|---|---|
| `TestSendAndStatus` | send + status 基本路径 |
| `TestSendWait` | 等待 prompt 并返回输出 |
| `TestSendWaitIgnoresPromptInsideCommandEcho` | 回显行里的 prompt 不算完成 |
| `TestSendWaitTimesOutWhenOnlyTheEchoContainsThePrompt` | 只有回显包含 prompt 时超时 |
| `TestExpectSendAndExpectSendWait` | 先等文本再发送 |
| `TestSendDataLimit` | 4096 字节 `data` 可发送（写入 data+CRLF），4097 字节返回 `too_large` 且不写入 |
| `TestSendDataLimitRejectsBeforeWaiting` | 四个写命令在读 expect/prompt 之前就拒绝超限请求；空 data 仍是 `bad_request` |
| `TestLongSendWaitStillGetsAResponse` | 长时间等待仍有响应写回 |
| `TestOversizedRequestIsRejected` | 超过请求上限 1 字节的请求被拒绝 |
| `TestTCPAuthentication` | Windows 风格 TCP 必须带 token |
| `TestSocketAndSessionFilePermissions` | Unix 检查 socket 和 session 文件权限 0600；Windows 检查回环 TCP 端点在发现文件里带 token |
| `TestSessionFileSymlinkIsNotFollowed` | 不跟随被种植的符号链接 |
| `TestLoadSessionRejectsForeignEndpoints` | 拒绝其他用户/非回环端点 |
| `TestClosingAnOlderSessionKeepsTheNewerSocket` | 旧实例退出不删除新会话的 socket 和发现文件 |
| `TestBridgeAndShareControls` | bridge/share 运行时控制 |
| `TestLogAndUnknown` | log 命令与未知命令错误码 |
| `TestLiveSession` | 只把 API 有响应的会话视为 live；关闭后不再 live |
| `TestSessionFileRecordsWebConsole` | `SetWeb` 在 `Start` 前写入，发现文件带上 `web`/`web_token` |
| `TestSetWebAfterStartFails` | `Start` 之后再 `SetWeb` 报错，而不是静默无效 |
| `TestValidWebURL` | 只接受 loopback 的 http/https；远程地址、非 http、裸 host 都被拒 |
| `TestLoadSessionRejectsForeignWebURL` | 被植入的发现文件若把控制台指向远程页面，整条记录被拒 |

## internal/link

TLS 拨号、握手、心跳和重连。

| 用例 | 说明 |
|---|---|
| `TestHandshakeAndFrameDispatch` | HELLO/HEARTBEAT 与帧分发 |
| `TestReconnectsAfterDisconnect` | 断线后自动重连 |
| `TestAuthErrorIsFatal` | 认证失败不再重试 |
| `TestHeartbeatTimeoutTriggersReconnect` | 心跳超时触发重连 |
| `TestDialFailureRetriesUntilContextDone` | 拨号失败退避重试到取消 |
| `TestBackoffAndJitter` | 退避区间和抖动 |
| `TestTLSDialerValidation` | TLS 配置校验 |

## internal/bridge

bridge 运行时：回放、实时流、TX、状态。

| 用例 | 说明 |
|---|---|
| `TestHelloAndHeartbeat` | 启动握手和心跳 |
| `TestReplayLastN` / `TestReplayChunking` | 按 last_n 回放并分块 |
| `TestReplayGapBeforeOldest` | 请求早于最旧序号时报告 GAP |
| `TestLiveStreamAfterReplay` | 回放结束切到实时 |
| `TestLiveStreamGapOnOverflow` | 实时溢出产生 GAP |
| `TestTXWritesSerialAndAcks` | TX 写入串口并回 ACK |
| `TestReadOnlyShareRejectsTX` | 只读共享拒绝 TX |
| `TestSerialStatusForwardedAndTracked` | 串口状态转发 |
| `TestReplaySkipsWindowAlreadyStreamedLive` | 避免回放与实时重复 |
| `TestWriteFailureAndTimeoutAreReported` | 写失败/超时上报 |

## internal/relay

relay 的鉴权、ACL、租约、转发和限流。

| 用例 | 说明 |
|---|---|
| `TestEndToEndForwarding` | bridge ↔ relay ↔ client 全链路 |
| `TestBusySecondClient` | 单客户端占用时返回 busy |
| `TestAuthAndOfflineErrors` | 错误 token / 离线 endpoint |
| `TestPublishScopeDenied` | 只有 consume 权限的凭证不能 bridge |
| `TestConsumeWildcardPlatform` | consume scope 用 `platform = "*"` 匹配任意平台，只读模式仍生效，且不授予 publish |
| `TestPublishRejectsWildcardPlatform` | publish scope 的平台写 `*` 时加载报错，避免一个凭证冒充任意平台 |
| `TestConsumeScopeDenied` | 没有 consume 权限的凭证不能 attach |
| `TestUnknownEndpointIsOffline` | 自由命名下未知 endpoint 返回 offline |
| `TestListEndpoints` / `TestListFiltersByScope` | LIST 按平台分组并按权限过滤 |
| `TestLeaseExpires` | 写租约过期 |
| `TestCredentialScopes` / `TestMissingConsumeModeIsReadOnly` | publish/consume 权限和默认只读 |
| `TestReadOnlyClientCannotWrite` | 只读客户端不能写 |
| `TestStreamStopPrecedesNextStreamStart` | 旧流先停再开新流 |
| `TestClientPeerKeepsControlFramesAndByteBudget` | 控制帧不丢、DATA 按预算丢弃 |
| `TestMaxConnections` | 最大连接数限制 |
| `TestMultipleEndpointsAreIsolated` | 同平台多 endpoint 互不干扰 |
| `TestFreeEndpointName` | endpoint 名称由 bridge 自由选择 |
| `TestLoadTokensRejectsBadFiles` | credentials 文件格式校验 |
| `TestLoadAuthMergesFileAndDir` | tokens.toml 与 credentials.d 合并 |
| `TestLoadAuthRequiresASource` / `TestLoadAuthAllowsEmptySources` | 来源必填、允许空表（全部吊销） |
| `TestLoadAuthRejectsDuplicateName` / `TestLoadAuthRejectsDuplicateToken` | 跨文件重名/重 token 拒绝 |
| `TestLoadCredentialsDirIgnoresTempAndDotfiles` | 忽略临时文件和点文件 |
| `TestLoadCredentialsDirRejectsSymlink` | 拒绝符号链接 |
| `TestLoadCredentialsDirWarnsOnMode` | 非 0600 给出警告 |
| `TestServerReloadAddAndRevoke` | SIGHUP 重载后新握手生效、旧连接不断 |
| `TestServerReloadKeepsPreviousOnError` | 非法文件保留旧快照 |
| `TestServerReloadConcurrentAuth` | 并发鉴权与重载无竞态 |

## internal/remote

attach 作为本地会话源。

| 用例 | 说明 |
|---|---|
| `TestSourceAttachDataAndTX` | ATTACH、数据、TX |
| `TestSourceDeduplicatesAndDetectsGaps` | 重复帧去重、GAP 检测 |
| `TestBridgeGapDoesNotSkipUndeliveredReplay` | GAP 不跳过未交付回放 |
| `TestReadOnlyModeRefusesWrites` | 只读模式拒绝写入 |
| `TestRelayErrorsAreVisibleAndOnlyLeaseRevokesWrites` | 错误可见，只有租约错误降级 |
| `TestListOnConn` | LIST_REQ 解析平台/endpoint |
| `TestListOnConnError` | relay 错误码返回给调用方 |

## internal/config

bridge/relay 配置。

| 用例 | 说明 |
|---|---|
| `TestDefaultsMatchDesign` | 默认值与设计一致 |
| `TestLoadKeepsDefaultsForMissingKeys` | 缺省字段保留默认值 |
| `TestEnvTokenOverridesFile` | 环境变量覆盖文件 token |
| `TestValidation` / `TestValidateFillsZeroLimits` | 校验和上限补全 |
| `TestUnknownKeysAndReservedValuesWarn` | 未知键和保留值给出警告 |
| `TestExpandWindowsStyleEnv` | Windows 风格环境变量展开 |

## internal/connections

连接档案、token 优先级和邀请码。

| 用例 | 说明 |
|---|---|
| `TestSaveLoadAndResolve` | 写入/读取 connections.toml 并解析默认档案 |
| `TestResolvePrecedence` | flag > profile，CA `~` 展开 |
| `TestResolveTokenFile` | token_file 读取并去除空白 |
| `TestResolveUnknown` | 未知档案/默认档案报错 |
| `TestInviteRoundTrip` | 邀请码编码/解码（含 `platform` 字段）、TLS 校验、非法平台名被拒 |
| `TestUpsertDefaults` | pair 写入时补 default |
| `TestImportInvite` | 导入邀请码、重复覆盖、profile 列表排序；邀请码的 `platform` 写入 profile 并由 `Resolve` 带出 |
| `TestCAFilePathIsExpanded` | CA 路径展开 |

## internal/app

控制 CLI 参数兼容，以及网关接线。

| 用例 | 说明 |
|---|---|
| `TestReorderCtlArgs` / `TestReorderCtlEqualsForm` | ctl 子命令参数顺序兼容 |
| `TestReorderArgsMovesPositionalAfterFlags` / `TestReorderArgsKeepsEqualsForm` | `attach`/`bridge`/`pair` 的位置参数移到标志之后，`--flag=value` 形式保持原样 |
| `TestReorderArgsBoolFlagDoesNotSwallowNextFlag` | 布尔标志（如 `--web-write`）不吞掉后面的 `--log-dir` 路径；回归：日志目录不会再变成 `--log-timestamps=true` |
| `TestRunSendRejectsOversizedCommand` | 超过 4096 字节的 send 在连接会话前退出 2，并说明实际长度和上限 |
| `TestWriteWebReady` | ready 行是一条带 url/token 的 JSON，写到继承的描述符 |
| `TestWriteWebReadyRefusesStdStreams` | 拒绝 fd 0/1/2，避免关掉标准流 |
| `TestWebGatewayServesLiveSession` | 真实 `clientBackend` + 网关 + WebSocket：hello、回放、实时帧、status 一致 |
| `TestWebGatewayWriteWiring` | `--web-write` 传到网关；按键经真实 backend 写到设备 |
| `TestWebURLPrintsAddressWithToken` | `web-url -S` 输出带 token 的 URL |
| `TestWebURLJSONSplitsURLAndToken` | `--json` 把 url 和 token 分开，供桌面壳使用 |
| `TestWebURLNoToken` | `--no-token` 只输出裸 URL |
| `TestWebURLWithoutConsoleExplainsTheFlag` | 会话没有 `--web` 时退出 1 并提示加 `--web` |
| `TestListJSONExposesWebWithoutToken` | `ls --json` 带 `web`，且绝不输出 token |
| `TestVersionJSONListsCapabilities` | `version --json` 的字段和 capabilities 列表（含 `ports-json`、`defaults-json`、`skill-install`） |
| `TestRunPortsJSON` | `ports --json` 输出设备名和 USB 元数据 |
| `TestRunPortsText` | 默认输出一行一个设备名 |
| `TestRunPortsEmptyListIsArray` | 没有串口时输出 `[]` 而不是 null |
| `TestRunPortsError` | 枚举失败退出 1 并说明原因 |
| `TestRunDefaultsJSON` | `defaults --json` 输出与 `defaultLogDir()` 一致 |
| `TestRunDefaultsText` | 默认输出一行 log 目录路径 |
| `TestRunConnectionsJSON` | `connections --json` 输出 default/path/relay，且不泄漏 token |
| `TestRunConnectionsText` | 默认输出一行一个 profile 名称 |
| `TestRunConnectionsEmpty` | 没有 connections.toml 时输出空数组 |
| `TestRunEndpointsJSON` | 解析 profile 并输出 relay catalog，token 不落 JSON |
| `TestRunEndpointsTextAndErrors` | 文本输出、relay 错误、未知 profile |
| `TestRunPairJSON` | `pair --json` 输出 profile/relay/config，且不泄漏 token |
| `TestRunRelayInviteFromCredentialsDir` | `relay invite` 能读到 credentials_dir 里的凭证 |
| `TestRunRelayInvitePlatform` | `relay invite` 从唯一的 publish 平台推断 `platform`；`--platform` 覆盖；多个平台时不猜测 |
| `TestBridgePlatformPrecedence` | bridge 平台优先级：`--platform` > `平台/端点` 参数 > profile > 连接名 |
| `TestBridgePlatformFallsBackToConnectionName` | 老邀请码（profile 无 platform）仍按连接名取平台 |
| `TestRelayCredentialAddListRevoke` | 新增/列出/吊销凭证，文件 0600，列表不输出 token |
| `TestRelayCredentialAddValidation` | 缺 scope、publish 带 mode、非法名称 |
| `TestRelayCredentialAddForceAndStdin` | 重名拒绝、`--force` 轮换、`--token-stdin` 不回显 |
| `TestRelayCredentialReloadSignalsPID` | 写入后按 pid 文件发 SIGHUP |
| `TestRelayCredentialRevokeRefusesSharedFile` | 拒绝删除含多凭证的文件 |
| `TestRunRelayReload` | `relay reload` 读取 pid 并发送信号 |
| `TestParseScopes` | `platform/endpoint[@ro|@rw]` 解析 |
| `TestSkillInstallCreatesCanonicalAndLinks` | `skill install` 写 `~/.agents/skills/ttypal/SKILL.md` 和 manifest，只给已存在的 harness 目录建链接；第二次安装不重写；`status` 报 up_to_date/managed_by=ttypal |
| `TestSkillInstallOverwritesCSkillsCopy` | cskills 管理的旧副本被覆盖，`SKILL.md.bak` 保留旧内容，`.cskills-meta.json` 只更新 `fileHashes`/`updatedAt`，`version` 不变 |
| `TestSkillUninstallRemovesOnlyManagedFiles` | 卸载删除链接、文件和 manifest，保留 harness 目录本身 |
| `TestSkillInstallAdoptsForeignLink` | harness 目录里指向别处的旧链接被改指到 canonical 目录 |
| `TestSkillInstallSkipsUnchangedState` | 内容、manifest 和 cskills `fileHashes` 都一致时，二次安装不重写任何文件（mtime 不变） |

## internal/web

只读浏览器控制台。

| 用例 | 说明 |
|---|---|
| `TestNormalizeAddr` | `--web` 简写归一；裸端口和 `:端口` 都落到 loopback，`0` 取随机端口 |
| `TestStatusRequiresToken` | 无 token / 错 token 返回 401，正确 token 返回计数器 |
| `TestPageSetsCookieAndDropsToken` | 页面首次带 token 换 HttpOnly、SameSite=Strict 的 cookie 并重定向，之后靠 cookie 取页面和静态资源 |
| `TestPageInCrossSiteIframeKeepsToken` | 跨站 iframe 请求（`Sec-Fetch-Dest: iframe`）不重定向，token 写进页面资源 URL，静态资源和 WebSocket 无需 cookie 即可用 |
| `TestForeignHostRejected` | `Host` 不是本监听地址时 403（防 DNS rebinding） |
| `TestForeignOriginRejected` | 跨源 `Origin` 的 WebSocket 握手被拒 |
| `TestWebSocketWithoutToken` | 无 token 的升级请求返回 401 |
| `TestReplayThenLive` | 先回放历史帧再收实时帧，hello 声明 read_only |
| `TestResumeFromSeq` | `from_seq` 精确续传，不重复不跳过 |
| `TestReplayIsChunked` | 大段回放拆成 ≤32 KiB 的帧，seq 连续 |
| `TestGapIsVisibleInSeq` | 环形缓冲区溢出后首帧 seq 等于 oldest，浏览器据此画 gap |
| `TestBadFromSeq` | 非法的 `from_seq` 返回 400 |
| `TestSessionEndSendsEnd` | 会话结束时下发 `end` 并正常关闭 |
| `TestStateMessagesCarryCounters` | 周期性 `state` 帧带 rx_seq 和端口 |
| `TestReadOnlyGatewayHasNoWriteRoute` | 向网关 POST 写接口得到 405/404，确认没有写路径 |
| `TestURLWithTokenEscapesSecret` | token 在 URL 中正确转义 |
| `TestReadOnlyRejectsInput` | 只读网关收到键盘帧先回 `read_only` 再关闭，且不写设备 |
| `TestWriteModeTypesToDevice` | 可写模式下键盘字节到达设备 |
| `TestLeaseIsExclusive` | 写租约互斥：等待者输入被丢弃，`takeover` 后原持有者立即失效 |
| `TestLeaseHandsOverOnDisconnect` | 持有者断开后租约自动移交给等待者（刷新不降级为只读） |
| `TestTakeoverIgnoredWhenReadOnly` | 只读模式下 `takeover` 不产生租约 |
| `TestDirectoryRequiresTokenAndSetsCookie` | 目录页无/错 token 401；正确 token 303 并设置 HttpOnly、SameSite=Strict、按端口命名的 cookie |
| `TestDirectoryListsConsoles` | 列出 live 会话、`WRITE`/`READ-ONLY`/`unreachable`/`no console` 标签、console 链接带各自 token、无缓存、带 CSP |
| `TestDirectoryRejectsForeignHost` | 目录页同样校验 `Host`，跨源 Host 403 |
| `TestDirectoryMethodsAndPaths` | 只服务 `/`；未知路径 404，POST 405 |
| `TestDirectoryReportsListError` | 发现列表失败时 500 且页面显示错误 |
| `TestDirectoryEmpty` | 无会话时显示空状态提示 |
| `TestConsoleURLEdgeCases` | 链接拼接保留已有 query、兼容有无尾斜杠、空 token |
| `TestGateCookiesArePerPort` | 目录与各控制台的 cookie 名按端口区分，同一浏览器互不覆盖 |

## internal/app（浏览器目录）

| 用例 | 说明 |
|---|---|
| `TestProbeConsole` | `/api/status` 的 `read_only` 决定 WRITE/READ-ONLY；错 token、端口关闭、非法 URL 都判为不可达 |
| `TestListConsoleSessions` | 从真实发现文件生成目录行，带 web/token，并只保留 live 会话 |

## internal/launchui

当前命令面板的 shell 转义。

| 用例 | 说明 |
|---|---|
| `TestShellQuote` | POSIX 单引号转义、空格、单引号、URL |
| `TestWindowsQuote` | Windows 空格和引号 |
| `TestApplyRemoteTargetsFiltersAndSelects` | 自动过滤离线/busy endpoint 并选中第一个可用项 |
| `TestApplyRemoteTargetsEmpty` | 无可用 endpoint 时下拉框为空 |
| `TestApplyBridgeTargets` | 从 publish scope 自动选平台和精确 endpoint |
| `TestApplyBridgeTargetsWildcardDoesNotFillEndpoint` | `*` 不自动填 endpoint |
| `TestNewUIWithSavedRemoteMode` | 保存的 attach 模式启动不 panic |
| `TestNewUIWithSavedBridgeMode` | 保存的 bridge 模式启动不 panic |

## internal/launcher

启动器设置与命令组装（无 UI 依赖）。

| 用例 | 说明 |
|---|---|
| `TestArgsClient` | client/bridge 使用 `--bridge-connection`，不导出 token |
| `TestArgsAttach` | attach 使用 `--connection`，不导出 token |
| `TestValidateRejectsIncompleteConfig` | 空串口、非法时长、缺连接档案/平台/endpoint 被拒绝 |
| `TestConnectionProfilesDoNotExportTokens` | 连接档案不注入 TTYPAL_* 环境变量 |
| `TestSessionNamePerMode` | local/attach/bridge 各自会话名和默认值 |
| `TestFormScrollStateCountsItemsAndButtons` | 滚动条计算表单内容高度和偏移 |
| `TestScrollBarClickMovesFocus` | 点击/拖动滚动条移动表单焦点 |
| `TestEmptyTokensDoNotOverrideEnvironment` | 空 token 不覆盖已有环境变量 |
| `TestCommandWorksForIncompleteForm` | 表单未完成时仍能生成预览命令 |

## desktop（独立 module）

桌面壳原型：Wails v3 单窗口多标签（launcher 标签 + iframe 控制台标签）。在 `desktop/` 下运行：

```bash
# Linux/macOS：purego 标签，无需显示
CGO_ENABLED=0 go test -tags purego,gtk3 ./...
```

```powershell
# Windows：默认 WebView2 后端
go test ./...
```

Windows 上使用 POSIX shell stub 的假内核用例会跳过；启动行解析、内核探测和
loopback 判定照常运行。

| 用例 | 说明 |
|---|---|
| `TestParseStartOutput` | 解析 headless 启动行的 session/pid/port/log 和独立 `web=` 行 |
| `TestProbeCore` | 通过 `TTYPAL_BIN` 找到内核，读取版本、协议和能力；隔离 PATH，避免命中所安装的 ttypal |
| `TestProbeCoreRejectsOldBinary` | 缺少 `web-url` 的旧内核被拒绝并给出原因；隔离 PATH，不依赖本机环境 |
| `TestCoreListStartStopAndConsoleURL` | `ls --json` / `ports --json` / `defaults --json` 解析、start 参数（`--headless --web 0 --web-write`）、`web-url`、stop |
| `TestCoreStartReadOnlySkipsWebWrite` | 只读启动不传 `--web-write` |
| `TestCoreStartAdvancedFlags` | Advanced 页字段映射到 `--vid/--pid/--serial/--log-*/--last-n/--no-api/--duration` |
| `TestCoreStartAttach` | attach 参数（connection/platform/endpoint/mode），不传串口 flags |
| `TestCoreStartAttachRejectsWriteWhenReadOnly` | ro attach 拒绝浏览器写 |
| `TestCoreStartBridge` | `client --bridge --bridge-* --share` 参数 |
| `TestCoreStartRejectsUnknownMode` | 未知 mode 在启动前被拒绝 |
| `TestCoreConnectionsEndpointsPair` | `connections --json` / `endpoints --json` / `pair --json` 解析 |
| `TestCoreStartRejectsBadDuration` | 非法 duration 在启动前被拒绝 |
| `TestCoreStartRejectsWriteWithoutCapability` | 内核没有 `web-write` 时拒绝可写启动 |
| `TestConsoleURLRejectsRemoteAddress` | `web-url` 返回非 loopback 地址时拒绝嵌入 |
| `TestIsLoopbackHost` | localhost/127.0.0.1/::1 判定 |
| `TestManagerTracksOwnedSessions` | 只列出 live；启动后标记 owned；`Console` / `Ports` / `Defaults` / `Connections` / `Endpoints` / `Pair` 返回内核结果；停止后从 owned 移除；`ownedLive` 取交集 |
| `TestManagerWithoutCore` | 找不到内核时 status/list/start/Console/Ports/Defaults/Connections/Endpoints/Pair 都返回可读错误，窗口不崩 |
| `TestInstallPayloadsSkipsUnchangedFile` | 内嵌载荷写入为 0755；内容不变时第二次安装不改 mtime |
| `TestInstallPayloadsKeepsFileThatCannotBeReplaced` | 目标无法替换（模拟运行中的 exe）时保留旧文件并给出警告，不中断启动 |
| `TestInstalledNameUsesExeSuffixOnWindows` | Windows 上解包名带 `.exe`（`os/exec` 不能启动无扩展名文件），其他平台不带 |
| `TestRemoveLegacyName` | Windows 启动时删除旧版无扩展名副本；非 Windows 保留原文件 |
| `TestExposeOnPathLinksIntoWritableDirectory` | 在 PATH 中第一个可写目录建软链并让 `LookPath` 命中；第二次启动不重复建链、不产生警告 |
| `TestExposeOnPathReplacesUnmanagedFile` | PATH 目录里已有的手工 `ttypal` 被改名为 `.bak` 并换成软链；备份路径以 note 返回，不算 warning |
| `TestExposeOnPathReportsReadOnlyPATH` | PATH 全部不可写时给出降级警告（root 跳过） |
| `TestSetupNotice` | 无警告时横幅为空；有警告时合并成一行 |
| `TestQuitMessageListsEveryLiveSession` | 退出弹窗列出所有存活会话的名称/端口/波特率/pid，并标注非本窗口启动的会话 |
| `TestQuitMessageSingleSession` | 单个会话的文案与数量正确 |
| `TestSettingsRoundTrip` | 表单设置写入 `desktop.json`（0600）后能原样读回 |
| `TestSettingsIgnoresCorruptFile` | 配置文件损坏时返回空设置，启动不受影响 |
| `TestLiveSession`（`integration` tag） | 真串口：真实 start/list/web-url/stop（Linux 用 `TTYPAL_TEST_PORT=/dev/ttyUSB3`，Windows 用 `COM5`） |
