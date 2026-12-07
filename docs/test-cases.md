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
| `TestUpdatesFanOutWakesBothConsumers` | TUI 和 bridge 都被唤醒 |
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
| `TestLongSendWaitStillGetsAResponse` | 长时间等待仍有响应写回 |
| `TestOversizedRequestIsRejected` | 超过 1 MiB 的请求被拒绝 |
| `TestTCPAuthentication` | Windows 风格 TCP 必须带 token |
| `TestSocketAndSessionFilePermissions` | socket 和 session 文件权限 0600 |
| `TestSessionFileSymlinkIsNotFollowed` | 不跟随被种植的符号链接 |
| `TestLoadSessionRejectsForeignEndpoints` | 拒绝其他用户/非回环端点 |
| `TestClosingAnOlderSessionKeepsTheNewerSocket` | 旧实例退出不删除新 socket |
| `TestBridgeAndShareControls` | bridge/share 运行时控制 |
| `TestLogAndUnknown` | log 命令与未知命令错误码 |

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
| `TestAuthAndOfflineErrors` | 错误 token / 离线设备 |
| `TestUnknownDeviceIsNotFound` | 未知设备返回 not_found |
| `TestListDevices` / `TestListResponseJSON` | LIST 按 ACL 过滤 |
| `TestLeaseExpires` | 写租约过期 |
| `TestTokenACL` / `TestMissingACLModeIsReadOnly` | ACL 和默认只读 |
| `TestReadOnlyClientCannotWrite` | 只读客户端不能写 |
| `TestDeviceClientAllowlist` | 设备级 client 白名单 |
| `TestStreamStopPrecedesNextStreamStart` | 旧流先停再开新流 |
| `TestClientPeerKeepsControlFramesAndByteBudget` | 控制帧不丢、DATA 按预算丢弃 |
| `TestMaxConnections` | 最大连接数限制 |
| `TestMultipleDevicesAreIsolated` | 多设备互不干扰 |
| `TestLoadTokensRejectsBadFiles` | token 文件权限/格式校验 |

## internal/remote

attach 作为本地会话源。

| 用例 | 说明 |
|---|---|
| `TestSourceAttachDataAndTX` | ATTACH、数据、TX |
| `TestSourceDeduplicatesAndDetectsGaps` | 重复帧去重、GAP 检测 |
| `TestBridgeGapDoesNotSkipUndeliveredReplay` | GAP 不跳过未交付回放 |
| `TestReadOnlyModeRefusesWrites` | 只读模式拒绝写入 |
| `TestRelayErrorsAreVisibleAndOnlyLeaseRevokesWrites` | 错误可见，只有租约错误降级 |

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
| `TestCAFilePathIsExpanded` | CA 路径展开 |

## internal/app

TUI 键位、控制 CLI、launcher 流程。

| 用例 | 说明 |
|---|---|
| `TestCtrlGTogglesFocus` | Ctrl-G 切换日志/输入焦点 |
| `TestMouseFocusButton` | 鼠标点击按钮 |
| `TestClickLogAreaFocusesLog` / `TestClickInputLineSwitchesToEdit` | 点击区域切换焦点 |
| `TestLogFocusSendsKeysDirectly` | 日志焦点下按键直达设备 |
| `TestEditTabDoesNotSend` | 编辑焦点下 Tab 不发送 |
| `TestFeedHandlesCRLFAndANSI` | CRLF 和 ANSI 序列渲染 |
| `TestFeedHandlesBackspaceAndCR` | 退格和回车渲染 |
| `TestFeedHoldsIncompleteUTF8` | 不完整 UTF-8 暂存 |
| `TestInvalidUTF8DoesNotFreezeTheView` | 非法 UTF-8 不冻结界面 |
| `TestSplitAnsiSequenceIsStripped` | 跨块 ANSI 序列被剥离 |
| `TestScrollClamped` | 滚动范围限制 |
| `TestToolbarHitTestingUsesDisplayWidth` | 工具栏点击按显示宽度计算 |
| `TestReorderCtlArgs` / `TestReorderCtlEqualsForm` | ctl 子命令参数顺序兼容 |

## internal/launcher

启动器表单。

| 用例 | 说明 |
|---|---|
| `TestBridgeFieldsVisibility` | bridge 字段按开关显示 |
| `TestCurrentSettings` / `TestCurrentSettingsRejectsBadBaud` | 表单转设置并校验波特率 |
| `TestCycleWrapsAtBothEnds` | 选项循环边界 |
| `TestMoveFocusSkipsHiddenBridgeFields` | 焦点跳过隐藏字段 |
| `TestMouseClickOnShortTerminalHitsTheRightField` | 短终端下点击命中正确字段 |
| `TestTextFieldAcceptsSpaceAndMultibyteBackspace` | 文本输入和退格 |
| `TestFormLayoutMatchesView` | 布局与渲染一致 |
