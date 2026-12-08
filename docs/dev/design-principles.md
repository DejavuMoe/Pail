# Desktop UI Design & Interaction Principles

1. **Neutral surfaces and hierarchy:** One neutral fill per card, panel, or dialog (`Surface` + `BorderStrong` for editable controls; `well` with 1px `Border` for nested lists, code, or previews). Do not mix `Sidebar` inside cards or add colored left-edge accent bars.
2. **Two-cue state rule:** Neutral fills differ by only ~1.2:1, so selected, on, and current states always combine at least two cues (e.g., `ActiveFill` + `Text` in place of `TextMuted`; `Raised` + `BorderStrong` + `Text`; `ActiveFill` + `BorderStrong` + `Text`; 2px `Accent` underline + `Text` weight 500). Menu/palette current values use an `Accent` checkmark without bolding; keyboard/hover cursor uses `ActiveFill`.
3. **One neutral "current" fill:** Every current or chosen row (sidebar, Settings rail, bucket-settings nav, tool lists, version rows, table rows, menu and palette cursor) uses `ActiveFill`, focused or not; hover uses `SurfaceHover`. `Accent` is for primary buttons, switches and checkboxes that are on, checkmarks, links, the 2px tab underline, the theme-card ring, progress, and folder icons. The `Selection` hue is for selected text, the drag marquee, and drop targets only: never a row or a nav item.
4. **Focus ring:** The `Focus` ring marks one control with the keyboard focus, never a container. Menus, popovers, dialogs, the palette, lists, and tables hold their keys without a ring (`FocusRing(false)`, or a zero-size key holder as `menuLayer` does), and show the cursor row instead. A control that touches its neighbours or the edge of what clips it (a list row, a tab, a table header cell, a full-width button) draws its ring inside (`ringInside`), so it is never cut. A field shows focus by its `Focus` border alone, with no ring over it.
5. **Buttons & confirmations:** Show at most one solid primary/danger button at a time; other actions use ghost or outlined secondary buttons. Prompt for confirmation only on irreversible or data-deleting operations (deleting objects/versions/buckets, emptying buckets, moving bucket contents, deleting accounts/secrets, aborting multipart uploads, sync with deletes, removing bucket config, making ACL public, vault password/reset). Do NOT prompt for canceling transfers, drag-drop moves, restoring deleted items, multi-object header saves, or upload/download-only syncs.
6. **Concise UI copy & help:** Never put explanatory prose paragraphs in the UI. Truncated labels show full text via `tipIfCut`. Non-obvious settings show a `circle-help` (`?`) icon whose tooltip explains in 1–2 sentences what it does and when to change it.
7. **Chinese UI terminology glossary:**
   - Bucket: 存储桶 | Object: 对象 | Folder / Prefix: 文件夹 / 前缀
   - Upload / Download: 上传 / 下载 | Storage class: 存储类别 | Encryption: 加密
   - Signed URL: 预签名 URL | Version: 版本 | Delete marker: 删除标记
   - Sync: 同步 | Conflict: 冲突 | Endpoint: 端点 | Region: 区域 | Path-style: 路径样式
   - Access key: 访问密钥 | Secret key: 私有访问密钥（说明文字可简称"私有密钥"）
   - Secret: 机密 | Secret reference: 机密引用 | Vault: 加密保险库 | Master password: 主密码
   - Transfers: 传输 | Inspector: 检查器 | Tray icon: 托盘图标（界面文案写"通知区域"或"菜单栏"）
