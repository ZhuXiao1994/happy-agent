# 18 · 外部文件上传（/upload）

> 对应 `TODO-NEW.md` T8。本文件记录**设计 + 实现**，便于后来者理解为什么这样做、怎么改。
> 首版范围：**文本类文件**最小可用；图片（T7）、PDF/Office（解析层）为后续。

## 1. 定位：这是 B，不是 A

| | 含义 | 归属 |
|---|---|---|
| A · 读项目内文件 | agent 用 `Read` 读工作区内文本文件 | ✅ 早已有（`Read` 工具），**不是本功能** |
| **B · 外部文件上传** | 用户把**工作区之外**的文件传进来当对话输入 | ✅ **本功能（`/upload`）** |

区别的核心：A 受 `perm.Guard` 的 workspace 边界约束；B 是"用户显式上传"，**允许读工作区外文件**——
所以它需要一条独立的、受控的越界读通道（见 §5）。

## 2. 用法

```
/upload <文件路径> [更多路径...]
```

- 路径支持绝对/相对、**工作区外也行**；路径大小写保留（不被 ToLower）。
- 一次可传多个；单个失败不影响其它。
- 目前支持**文本类**（UTF-8 / GBK / 带 BOM）。图片/PDF/Office 会落盘但提示"暂不支持"。

示例：
```
/upload C:\Users\me\Desktop\需求.txt
/upload notes.md data.csv
```

## 3. 包结构

```
internal/attachments/
├── attachments.go   # 类型判定（magic bytes）、Inspect、ReadText/DecodeText、HasPrivateUse 判定
├── gbk_windows.go   # GBK 解码（Windows：syscall MultiByteToWideChar，零依赖）
├── gbk_other.go     # 非 Windows：不做 GBK（UTF-8 直接读）
└── store.go         # 落盘（复制到会话附件目录）+ 文件名清洗 + sha256 前缀命名
cmd/happy/live.go    # liveSession.UploadAttachments：编排 Inspect→Store→注入历史
internal/tui/repl.go # uploadFlow：命令分发 + 结果展示；Session 接口新增 UploadAttachments
internal/session/store.go # Record 增 Path/Kind 字段（附件元信息落盘）
```

`internal/attachments` 是**纯逻辑包**：不依赖 TUI、不依赖 perm、不依赖 session，便于单测。
`/upload` 的落盘/注入逻辑在 `cmd/happy/live.go`（那里才拿得到 store / 历史 / sessionID）。

## 4. 类型判定（magic bytes，不信扩展名）

抄 OpenCode 的做法：读文件头 8KB，按 **magic bytes** 判类型——

| 类型 | 判定依据 |
|---|---|
| image | PNG `\x89PNG\r\n\x1a\n`、JPEG `\xFF\xD8\xFF`、GIF、WebP(`RIFF...WEBP`) |
| pdf | `%PDF-` |
| office | ZIP 头 `PK\x03\x04` + 扩展名属于 docx/xlsx/pptx（ZIP 容器本身分不出是不是 Office，用扩展名辅助） |
| unsupported | 普通 zip、PE(`MZ`)、ELF、MP3、Ogg、MP4(ftyp) 等 |
| text | 无 NUL 字节，且能 UTF-8 解码或（Windows）GBK 解码 |

**为什么不信扩展名**：把 `evil.png` 改名成 `.txt` 不应被当文本读——按字节判能挡住。
**为什么 office 用扩展名辅助**：docx 与普通 zip 的 magic 相同，只能靠扩展名粗分；即使扩展名撒谎，
最坏是"把普通 zip 当 Office 送去解析"，解析层会自己拒绝，无安全问题。

## 5. 越界读与权限（安全关键）

`/upload` 要读工作区外文件，这与 `perm.Guard` 的 workspace 边界天然冲突。本功能的设计：

- **上传通道本身不做 Guard.Read 判定**：它是"用户显式点名要传这个文件"，语义上等同用户自己的
  文件操作（用户有权处置自己磁盘上的文件）。
- 因此**不改变任何其它工具（Read/Bash/Edit…）的边界**——这是关键：`/upload` 是一条独立通道，
  不是"把 Guard 边界放宽了"。
- 落盘目录在 `store.Dir/attachments/`（按 workspace 隔离），上传的文件不会污染工作区。
- 后续若要做"上传时二次确认"（default 模式询问），在 `liveSession.UploadAttachments` 入口加即可，
  不影响其它工具。

> 与 Codex `-i`、OpenCode `file://` 一致：主流 agent 上传都允许任意路径。定位是"用户可控的显式上传"，
> 不是"agent 自主越界"。

## 6. 落盘策略

- 复制（**不移动**）源文件 → 绝不破坏用户原始文件。
- 目录：`<数据根>/projects/<hash(workspace)>/attachments/<sessionID>/`
  - 数据根固定 = `~/.happy`（`internal/homedir`，不再有 HAPPY_HOME）。
  - 用 `store.Dir` 是为让"附件跟 workspace 走"（与 T5 workspace 化一致）。
  - **目录名 = 会话文件 id（`Writer.ID()`）**，不是运行时 `sessionID`（`s<纳秒>`）——
    必须与会话 id 一致，`DeleteSessions` / `CleanSessions` 才能按会话 id 精确删附件（见 §6.1）。
- 文件名：`<sha256前8位>-<原名>`（同名不覆盖、同内容可识别）。
- 会话记录：写一条 `Record{T:"attachment", Text:原名, Path:落盘路径, Kind:类型}`，
  **正文不写 JSONL**（正文已作为 user 消息进历史；JSONL 只存可复原的引用）。

## 6.1 附件生命周期：随会话一起删除

- **删除会话**（`/sessions` 删除、`Store.DeleteSessions`）：除删 jsonl + 索引外，
  **连带 `os.RemoveAll(attachments/<会话id>)`**，不留孤儿附件。
- **自动清理**（`Store.CleanSessions`，30 天/最近 50 个策略）：删旧会话时同样连带删附件目录。
- 这样"聊天记录能回看（附件还在）"与"删会话即彻底清理（附件一并删）"两个需求都满足。

## 7. 注入对话

- **文本类**：读全文（去 BOM / GBK 兜底），作为一条 **user 消息**追加进 `History`。
  - 消息头标注：`【已上传文件：<名>（<大小>，sha256:<前缀>）】`，正文是文件内容。
  - `Meta.Synthetic=true`、`Origin.Kind="upload"`——区别于真人发言，便于统计/审计。
  - 下一轮模型即可见（走正常历史）。
- **非文本类**（pdf/office/unsupported）：**落盘但不在本版注入**，返回明确原因让 REPL 提示。
- **图片**（T7，2026-11-18 已实现）：读盘 → 作为**带 Images 的多模态 user 消息**注入历史。
  - 消息正文：`【已上传图片：<名>（<大小>）】请结合这张图回答。`
  - `Images: [{MediaType, Data}]`，发请求时 llm 层编码成 `image_url` data URL。
  - 仅支持 PNG/JPEG/GIF/WebP；不做缩放/重编码；单图 20 MiB。
  - **模型不支持视觉时**：provider 返回的报错会被 `openai.bodyHint` 识别，提示"换视觉模型或用文字描述，
    别用 Bash 逐像素读图"——避免 agent 反复尝试读像素导致一串权限确认。

## 7.1 多模态协议形态

无图片的消息 `wireMessage.Content` 仍是**字符串**（对旧行为零影响）；有图片时变成数组：

```json
{
  "role": "user",
  "content": [
    {"type": "text", "text": "【已上传图片：cat.png（12.3 KB）】请结合这张图回答。"},
    {"type": "image_url", "image_url": {"url": "data:image/png;base64,iVBORw0KGgo..."}}
  ]
}
```

`core.Message.Images` 只存原始字节 + MIME，不存 base64（base64 在发请求时由 llm 层编码）。
`History.Snapshot` 对 Images 做深拷贝；`estimateMessage` 给每张图 +400 token 估值供压缩判断。

## 8. 限制

- **单文件 20 MiB**（`attachments.MaxBytes`，与 OpenCode 对齐）。超限拒绝并提示"如何缩小"。
- 不把巨文件整个读进内存：先 `Stat` 判大小，再只读头部判类型；文本读取只在 ≤20MiB 时发生。
- 编码无法解码时**报错而非返回乱码**（宁可让用户另存 UTF-8）。

## 9. 测试

- `internal/attachments/attachments_test.go`：类型判定（含"PNG 改名 .txt 仍判图片"）、BOM、GBK、
  Inspect（目录/缺失/上限）、Store（复制不改源、原名保留）、文件名清洗防逃逸。
- `internal/tui/upload_cmd_test.go`：命令分发、路径大小写保留、无参用法、注册表命中。
- `cmd/happy/upload_test.go`：端到端——文本注入历史（内容 + Synthetic + 角色）、图片不注入、
  缺失文件报错且不影响其它文件。

## 10. 后续（未做）

- ~~图片：依赖 T7 多模态~~ —— **T7 已实现（2026-11-18）**，见 §7/§7.1。
- **PDF / Office**：依赖文档解析层（MCP 或自写解析器）。
- **拖拽/粘贴**：终端投递文件路径不稳定，暂不做；路径式 `/upload` 是主入口。
- **CLI 参数**：`happy --image x.png "..."`（对齐 Codex `-i`），后续按需加。
- **图片归一化**：auto_resize / 尺寸上限（对齐 OpenCode），首版未做，按原图发送。
