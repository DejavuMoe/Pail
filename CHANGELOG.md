# Changelog

English | [简体中文](CHANGELOG.zh-CN.md)

All notable changes to this project are documented in this file. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [0.9.7] - 2026-12-17

### Changed

- The default **Part size** for new installs is now 8 MiB instead of 16 MiB. A part size you have already saved is kept.

### Fixed

- Large uploads through a proxy or gateway that buffers each part could fail with a timeout while the service was still receiving the part. Pail now waits up to 3 minutes for the reply to each part.

## [0.9.6] - 2026-12-14

### Changed

- Opening or closing the **Inspector** or **Transfers** panel now keeps the object table mounted instead of rebuilding it, making panel toggles much faster in large folders.
- Technical fields in the account and new-bucket dialogs (endpoints, regions, bucket names, keys, role ARNs, and proxy URLs) now start in ASCII keyboard mode so an active input method does not intercept typing.
- On Windows, idle graphics memory is released back to the system when the window rests; on Linux, software-rendered frames reuse a buffer pool and copy only changed regions.

### Fixed

- Opening a folder created by an object key with a leading slash (such as `/file.txt`, shown as `.`) and going up could crash the desktop app, and consecutive slashes (`a//`) skipped a parent level. Going up now steps cleanly to the parent prefix.
- Editing a bucket setting (such as a policy or CORS document) while a save was still in progress could lose the newer edits when the post-save refresh arrived, while the dialog still showed **Saved**. In-flight edits are now preserved and stay unsaved until you save again.
- Clicking **Run** twice quickly on a large sync plan could queue duplicate transfer groups. **Run** now stays disabled while the sync plan is being queued.
- On Windows volumes with Data Deduplication enabled, an upload sync failed completely if the local folder contained a deduplicated file. Reparse-point files are now skipped (and protected from deletion in mirror mode) so the rest of the sync completes.
- Entering a very large number of days in the custom **Signed URL** expiry box could overflow and generate a short-lived link instead of enforcing the 7-day limit. Values over 7 days are now always rejected.
- Saving S3 lifecycle rules in **Bucket settings** dropped the bucket's transition default minimum object size setting, silently resetting `varies_by_storage_class` buckets to AWS's 128 KB default. The setting is now preserved on save.
- Deleting an object version on the **Versions** tab cleared any other selected versions. Surviving selections now stay selected while removed versions are deselected.
- Clicking **Cancel** in the account dialog while edits to the active account were still saving left the sidebar buckets and object list showing the old configuration. The active account now reloads once the save finishes.
- On Windows, disconnecting assistive-technology clients no longer leaves stale accessibility links behind.

### Security

- Updated the indirect `github.com/cloudflare/circl` dependency to `v1.6.3` to address `CVE-2026-1229`.

## [0.9.5] - 2026-12-14

### Added

- In text boxes, `Ctrl+Up` and `Ctrl+Down` move the caret by paragraph (`Option+Up` and `Option+Down` on macOS).
- On Linux, text you select in Pail goes to the primary selection, and a middle click pastes the primary selection into a text box. Password fields are left out.

### Changed

- On Windows, **Show in folder** selects the file in the File Explorer window that already shows its folder, instead of opening a new window each time.

### Fixed

- On macOS, the window could stop drawing after an external display was unplugged and plugged back in, or after it was reopened from the Dock. It keeps drawing now.
- On Linux, with **Theme** set to **System**, Pail could start dark on a desktop set to light, as on KDE Plasma. It now follows the desktop's setting.
- On Linux, files dragged from GNOME Files, or from Dolphin under Hyprland, could not be dropped on Pail to upload them. They are accepted now.
- Pressing `Esc` with nothing to close took the keyboard focus away, so the next `Tab` started from the top of the window. The focus now stays where it was.

## [0.9.4] - 2026-12-11

### Changed

- Segmented controls, such as **Provider** in the account form and **Credential storage** in Settings, have a new look: the chosen option sits on a raised face with a soft shadow instead of an outline, and every option is as wide as the widest.

## [0.9.3] - 2026-12-11

### Security

- With an `https://` proxy, an HTTPS request to a server that had just been reached over plain HTTP could be sent to the proxy in a form the proxy could read. HTTPS requests now always use their own encrypted connection.
- A very long, invalid host name or a crafted JSON document could make Pail use excessive processor time or memory. Both are now rejected early.

### Fixed

- On Windows, the window flashed white when Pail started. It now opens in the colors of the theme.
- On Windows 10, a thin white line could show along the left, right and bottom edges of the active window. It no longer appears.
- On Windows, two-finger scrolling on a precision touchpad moved lists in mouse-wheel steps. It now scrolls smoothly.
- On Windows, the candidate window of an input method, such as Chinese Pinyin, could open away from the text being typed. It now stays next to that text.
- On Linux laptops with both Intel and NVIDIA graphics, Pail could quit unexpectedly at launch or when the window was resized. It now starts and resizes normally.
- Pail needs macOS 13 or later, but it could be opened on macOS 11 and 12. On those versions, macOS now says that Pail needs a newer macOS.
- Fast mouse-wheel scrolling in long lists started slowly and then kept coasting. Each notch now scrolls right away.
- The scroll bars of multi-line text boxes, such as **Excludes** of a sync job and **Invalidation paths** of a CloudFront invalidation, could not be dragged. They can be dragged again.

## [0.9.2] - 2026-12-08

### Changed

- Sorting large object tables and previewing sync jobs allocate less memory.
- Cross-origin S3 redirects no longer forward session tokens or customer encryption keys; oversized listing and download responses are rejected before exhausting memory or disk; repeated pagination tokens stop bulk listings with an error; CDN templates reject invalid bucket hostnames and non-HTTP(S) links; and locking the vault clears the master password from diagnostic redaction memory.

### Fixed

- Moving the pointer over an unselected row in the object table or a tool table showed no background highlight. Hovered rows now show the neutral hover highlight, while selected rows keep their active highlight whether hovered or not.
- Pressing `Esc` in an empty path-bar filter box left the filter box open instead of folding it back. It now folds as expected.
- Canceling a drag or releasing the pointer away from a row's checkbox could cause the next click on a checkbox to be ignored. The next click now works immediately.
- Switching away from and back to an object's **Permissions** tab while a permission change was saving could allow an earlier response to overwrite the newer access level. The tab now keeps the latest saved permission and refreshes from S3 if an older save finishes late.
- Canceling a quit after the window closed to the tray could stop background updates from reaching the reopened window. Background work now stays connected until Pail actually exits.

## [0.9.1] - 2026-12-08

### Fixed

- Closing a dialog, menu or popup while the window was redrawing could make Pail quit unexpectedly. It now closes normally.
- The mouse wheel moved long lists, such as the object table and the bucket list, in jumps. It scrolls them smoothly again.

## [0.9.0] - 2026-12-08

### Added

- The object table remembers your column order and widths, and supports multi-column sorting (`Shift`+click, or `⌘`+click on macOS, on additional column headings).

### Changed

- The desktop interface uses a rebuilt rendering engine that is faster and uses less memory. On Linux, Pail now uses GTK 4.14 or later and Vulkan, with built-in system tray support over D-Bus StatusNotifierItem (no `libayatana-appindicator3` package needed; requires Ubuntu 24.04+, Debian 13+, Fedora 40+, Arch Linux, or equivalent).
- The sidebar draws only the buckets in view, so an account with thousands of buckets opens and scrolls as quickly as one with a few.
- Changing the language in **Settings** takes effect in place: open dialogs, text being typed, the selection and the scroll position stay as they were.
- Selecting rows, transfer progress and editing a header or tag update only what changed. A header or tag being edited keeps its text and cursor when the object's details are read again.
- Closing the inspector or a tool, choosing another object, or switching accounts stops the reads they started, instead of letting them finish in the background.
- With the window closed to the tray, transfers, the steps that follow them and settings changes keep running, and the window shows their results when you open it again.
- The current sidebar item, the current section in **Settings**, the current row of a tool's list and selected table rows share one neutral gray highlight in place of the blue one. Blue now marks only primary buttons, switches, checkboxes, check marks and links.

### Removed

- Removed the built-in file preview tab for S3 objects from the inspector.

### Fixed

- The messages about a version list that is too long or that the storage service keeps repeating were always in English. They now follow the app's language.
- Quitting Pail while an update was replacing its files could leave an installation that would not start. Pail now finishes or undoes the replacement before it exits.
- Choosing another object while a deletion was starting cleared the new choice. It now stays selected.
- On macOS, **Settings** could show the `pail` command as not installed right after you installed it. It now shows it as installed.

## [0.8.1] - 2026-12-05

### Changed

- Closing Pail to the system tray releases the window and its graphics memory until you open it again, restoring the window at its previous position and size.
- Scrolling, hovering, and sorting large folders use less memory, and memory freed after closing large listings is returned to the system sooner.
- Previewing a picture larger than 16 megapixels scales the preview to 4096 pixels on the longer side, cutting preview memory roughly in half while still showing the picture's full dimensions.
- Starting Pail no longer blocks on temporary-file cleanup, and the app does not poll the vault in the background while the vault is locked or unused.
- Portable `.zip` and `.tar.gz` downloads use tighter compression, making archives slightly smaller.
- Linux `.deb` and `.rpm` packages recommend `ca-certificates` so HTTPS works out of the box on minimal systems.

### Fixed

- `pail help cloudfront` did not list `cloudfront ls`; it now shows both `cloudfront ls` and `cloudfront invalidate`.

## [0.8.0] - 2026-12-05

### Added

- Windows has an installer, `Pail-v<version>-windows-<arch>-setup.exe`. It needs no administrator rights: it installs Pail for your user, adds it to the Start menu and to **Settings › Apps**, puts the `pail` command on your `PATH`, and makes Pail open `pail://` setup links. Uninstalling removes all of that and keeps your accounts and settings. An installed copy still updates itself.
- macOS has a disk image, `Pail-v<version>-darwin-<arch>.dmg`: open it and drag Pail to Applications. On macOS, **Settings › Appearance › pail command** adds the `pail` command to `/usr/local/bin`.
- Linux has `.deb` and `.rpm` packages. They install Pail for every user in `/opt/pail`, with `pail` and `pail-desktop` in `/usr/bin`, and your package manager removes it. A copy installed from a package does not update itself; install the newer package.
- Linux has `Pail-v<version>-linux-<arch>-cli.tar.gz` with the command-line tool alone, a static program for servers and containers that also runs on Alpine Linux. It does not update itself; `pail update --check` says when a newer version is out.
- **Settings › Network › Use HTTP/2**, on by default. Turn it off if requests fail or stall through a proxy or with a service whose HTTP/2 misbehaves. On the command line: `pail settings set http2 off`.
- **Settings › Appearance › Software rendering** draws the window without the graphics card. Pail then uses less memory and avoids graphics driver problems; large windows can scroll less smoothly. It takes effect the next time Pail starts. On the command line: `pail settings set software-rendering on`.

### Changed

- The desktop app and `pail` are now one program, and `pail` starts it in command-line mode. The downloads and the installed files are about a third smaller. Keep `pail` and `pail-desktop` in the same folder; an update replaces both, as before.
- Listing a folder or a bucket with many objects takes less time and memory, in the app and in `pail ls`.
- Folder sizes are calculated faster for a folder with several large sub-folders: the sub-folders are listed at the same time, as many as **Bulk workers per task**, up to 8.
- Uploads to services that use HTTP/2 are faster, most of all on connections with high latency.
- Uploading a folder with `pail` takes about half the time when it holds many small files, and less memory.
- Downloads use about half the processor time.
- The preview of a sync job that downloads many files appears in a fraction of the time.
- The transfer list and the diagnostic log slow Pail down less while thousands of tasks run.

## [0.7.6] - 2026-12-03

### Changed

- When the keyboard focus leaves a table, its selected rows turn gray, so the blue fill shows which table takes your keys. The rows stay selected and their check boxes stay checked.
- A name, key or path shown with an ellipsis shows in full in its tooltip. One that fits has no tooltip repeating it. Object names in the file list had no tooltip before.
- Sorting a large folder takes less time, and clearing a filter brings back the loaded rows faster.

### Fixed

- Sorting the object table or receiving an earlier response for the same selection could discard unsaved header changes. The Headers tab now keeps those edits.

## [0.7.5] - 2026-12-03

### Changed

- A disabled button shows its tooltip when you point at it.

### Fixed

- On Tencent Cloud COS, deleting objects failed with "Missing required header for this request: Content-MD5", in the app and in `pail`, even for one file. Emptying a bucket, deleting versions, sync runs that delete remote objects, changing the tags or ACL of an object, and saving any bucket setting except transfer acceleration failed the same way. These requests now carry the Content-MD5 header that COS asks for.

## [0.7.4] - 2026-11-27

### Added

- The transfers panel shows an upload or download of several files as one batch row: the files done, the bytes done, the speed and the time left, with **Pause this batch**, **Resume this batch** and **Cancel this batch**. Below it are the files being transferred and one line that counts the queued ones.
- A running transfer says what it is doing while no data moves: **Preparing…**, **Compressing…**, **Verifying…**, **Decoding…** or **Finishing…**.
- A sync run ends with a message and an entry in **Recent operations**, and the open folder is refreshed when the run uploaded to its bucket.
- In `pail`, a second Ctrl+C exits at once. When the cleanup after the first one does not finish in time, a warning names `pail multipart ls` and `pail multipart abort`.

### Changed

- **Active** lists running transfers first, then paused, then queued ones. It used to put the newest task on top, so a folder upload showed its queued files and hid the ones being transferred.
- The taskbar and tray percentage covers the whole batch. It used to cover only the files running at that moment and fell back each time one finished.
- Speed limits apply to uploads and downloads of objects only, and a change takes effect at once. Before, listing a folder was slowed down as well, and a running transfer followed a new limit from its next part.
- **Pause all** and **Pause this batch** also pause the scan of a folder. A scan no longer takes one of the **Concurrent other tasks** slots, so copies and deletes start while folders are being transferred.
- **Restart** after an update, and quitting when the window closes, no longer wait for paused transfers. They are saved and come back paused.
- A canceled task is shown in neutral colors, not as an error. The scan of a folder is no longer listed under **Completed**.
- A batch that is paused shows one line with the number of its paused files.
- A picture of more than 40 megapixels is not opened in the preview.

### Fixed

- Upload progress stayed at 0% until a whole part (16 MiB by default) or a whole small file had been sent, then jumped. It now follows the bytes as they are sent, in the app and in `pail`.
- Uploads kept several parts of every file in memory: eight uploads at the default part size took about 900 MB. A file is now read as it is sent.
- Quitting during a folder upload or download lost the files the scan had not reached: only the queued files came back, and the batch ended as if it were complete. After a restart the scan now continues where it stopped.
- A transfer whose connection stopped moving data waited without end. After 60 seconds without data the request is stopped and sent again.
- The speed and time left of a stalled transfer kept their last value. They are now cleared.
- When `pail` changed the credential store while the app was open, the next settings change in the app wrote the old choice back, and the accounts lost their keys after a restart. The app now refuses to save and asks to be reopened.
- **Test connection** failed for an account that does not use the global proxy when the proxy password could not be read.
- With **Keep both (rename)**, an upload failed when the existing object could be listed but not read. The new file now gets a numbered name.
- A finished download reloaded the open folder and discarded its computed folder sizes.
- A delete request that was sent a second time after a broken connection and then refused was reported as "nothing was deleted". Its result is now reported as unknown.
- The window became slow with thousands of tasks in the transfers panel, with a large selection, and while typing in the filter of a large folder. Opening a preview no longer blocks the window while the file is decoded.
- The message after aborting a multipart upload was lost when you left the tool or hid the window before the abort finished.
- In **Sync jobs**, the bucket list stayed empty after it failed to load. It now shows the error and **Retry**.
- A language choice that could not be saved was dropped without a message.
- A damaged encrypted ZIP ended a download with "internal error". It is now reported as a damaged archive.
- An update download that is redirected from HTTPS to plain HTTP is refused. Folders left by an interrupted update are removed after a day.
- On macOS, saving a downloaded file could replace a file that appeared at the destination at the same moment.
- On Linux, the trash folder of another drive is used only when it is a real folder that belongs to you.

## [0.7.3] - 2026-11-25

### Fixed

- A setup link could not be pasted before the first account existed: **Add account from link…** was only in the account menu, which the welcome screen does not show. The welcome screen now has **Add from setup link…**, and **Add account** has **Fill in from a setup link…** at the top. A setup link on the clipboard is filled in when the paste dialog opens.
- On Linux, `pail://` links did not open Pail until it had been started once. `install.sh` now registers Pail for them.

## [0.7.2] - 2026-11-25

### Added

- Setup links share the settings of an account as a `pail://account` link. **Share setup link…** in the account menu makes one; it never holds the account's own keys, and you can add keys for the recipient. Clicking a link, or pasting it into **Add account from link…**, fills in **Add account**. The recipient checks the settings and saves the account, and the form still asks for any missing keys.

### Changed

- **Empty bucket…** and **Delete bucket…** moved from the bucket menu to **Bucket settings…** › **Empty or delete**. Their dialogs now open with a notice that the change happens on the storage service, not in Pail, and name the account and the service.
- The title of **Bucket settings** names the account and the service.
- **Remove account…** is now **Remove account from Pail…**.

## [0.7.1] - 2026-11-25

### Added

- Local AWS profile discovery for `aws login --profile` and other shared AWS profiles. In the account dialog, **AWS profile** lists the profiles found in your AWS config and credentials files with their authentication type and region, plus **Other…** for any custom name. On the command line, `pail account profiles` lists the same profiles. Thanks to @xjetry for contributing this in [#9](https://github.com/DejavuMoe/Pail/pull/9).
- Missing or expired `aws login` sessions report that re-authentication with `aws login` is needed, and Pail reloads updated AWS configuration files without a restart.

### Fixed

- Accounts using an AWS profile or the default credential chain ignored the profile's configured region and forced `us-east-1` when no region was set on the account. Omitting the region now uses the profile's region (or `AWS_REGION`), falling back to `us-east-1`. New buckets and public links use the same region.
- Creating an AWS bucket in a region other than the account's failed with `IllegalLocationConstraintException`. The request now goes to the new bucket's region.

## [0.7.0] - 2026-11-21

### Added

- Pail can update itself. In **Settings → Updates**, **Check now** looks for a new version, and Pail can also check the first time it starts each day or week; it is off by default. **Download and install** downloads the update, a much smaller delta update when there is one for your version, and **Restart** starts it when no transfer is running. Updates come from GitHub or pail.download, whichever you choose, with the other as the fallback, and are installed only when signed with the Pail release key. An update replaces the desktop app and the command line together.
- `pail update` installs a newer version from the command line, and `pail update --check` only reports it. `pail settings` has `update-check` and `update-source`.

### Changed

- Each archive unpacks into a folder named `Pail`, and the executables are named `pail-desktop` and `pail` (with `.exe` on Windows), without the version and platform.
- On macOS, the `pail` command-line tool is inside `Pail.app`, at `Pail.app/Contents/MacOS/pail`.
- The Linux archive has `install.sh`. It installs Pail to `~/.local/share/pail`, links `pail-desktop` and `pail` into `~/.local/bin` and adds Pail to your applications.
- The files of the latest release are also on pail.download; pan.zsh.moe no longer gets new releases.
- The command palette lists only the commands that can run at the moment, so a command stays in its own group whatever is selected. A search also finds the others, dimmed, for example **Download** with nothing selected. The **Unavailable here** group is gone.
- In **Settings → About**, the version opens its release notes, the license opens the license text, and each link has an icon for what it opens. **About Pail** is more compact: the version sits beside the name and opens its release notes, the author and license links share one line, and the third-party notices, which now include MyGo, link to the projects and their licenses on GitHub.

## [0.6.4] - 2026-11-21

### Changed

- With two or more items selected, the selection bar alone shows how many are selected and their size; the status bar no longer repeats it. A single selected folder shows no size in the status bar.
- When folders are among the selected items, or in the current folder, the inspector labels the sum "Size of objects": it counts only the objects, because S3 stores no size for a folder.
- **Settings** has its own row at the foot of the sidebar, below the tools, and stays there when the tools group is folded.
- The Settings page keeps its column in the middle of a wide window.
- The command palette shows **Theme** and **Language** as one row each, with the current value beside it. Choose one to see its values, and press Backspace or the arrow to go back. Typing still finds a value directly, for example "dark". Buckets have their own group, **Go to bucket**, listed by name.
- Shortcuts in menus and in the command palette are plain text, for example `Ctrl+Shift+U`.
- Section headings, bucket regions and counts are a size larger, and the current item of a list is no longer bold. In **Recent operations**, how long an operation took is shown in gray.
- The current bucket, tool and Settings section are marked in the same blue as selected rows. The grays of the light theme no longer turn yellow as they get darker, and the dark theme sets the sidebar, the list and panels further apart.
- In Settings, the **?** beside a setting shows when you point at its row.
- **Delete** is red in menus.
- An empty **Sync jobs** or **Upload rules** page shows **New job** or **Add rule** as the main button.

### Fixed

- Pointing at **Show deleted** or **Flat** while it is unavailable now shows why, for example that the bucket has no versions.
- The usage line of `pail restore` said a prefix takes an optional `-r`. It now lists the three forms: a key with `--version-id`, a key with `--deleted`, and a prefix with `--deleted -r`.

### Removed

- The Sky and Night color palettes. The light theme is always Paper and the dark theme always Graphite; if you had chosen Sky or Night, Pail now shows Paper or Graphite.

## [0.6.3] - 2026-11-19

### Added

- Two more color palettes: Sky for the light theme and Night for the dark theme, next to the existing Paper and Graphite. Choose one for each theme in **Settings › Appearance** or in the command palette. The window follows the theme with the palette chosen for it.

### Changed

- Settings shows its sections in a list beside the page. Choose a section to go to it. Each section is a group of rows with the control at the right edge.
- The theme is chosen from three previews: System, Light and Dark.
- Part size and the speed limits show their unit inside the field.
- The mark of the current item moves to the item you choose: the raised segment of a segmented control, the highlighted row in the sidebar and in Settings, the underline of a tab. A switch slides, and colors fade when the theme or its palette changes. With the system's reduce motion setting nothing moves.
- A long object key in a list (a confirmation, a sync preview, multipart uploads, signed URLs) is cut at its start, so the file name stays visible. Point at it to read the whole key.
- On macOS, the percentage beside the menu bar icon keeps its width while the number changes.

### Fixed

- Starting Pail again right after quitting no longer waits indefinitely when saving the unfinished transfers or stopping the tasks hangs. Pail now exits after at most 8 seconds.

## [0.6.2] - 2026-11-11

### Added

- Uploads and downloads can be paused and resumed, one file, a whole batch, or all at once from the transfers panel. A paused file starts again from the beginning when it resumes.
- Transfers that are still queued, running or paused when Pail quits come back paused at the next start.
- Copy and move between two accounts, also between different providers: paste objects copied in one account into a folder of another. The objects pass through your computer, with their headers, metadata, storage class and tags. A move deletes the source only after the copy is checked.
- Upload and download speed limits in **Settings › Transfers**, or `pail settings set upload-kibps` and `download-kibps`, shared by all accounts.
- **Restore from archive…** in the object menu, and `pail archive-restore`, restore objects from S3 Glacier Flexible Retrieval or Deep Archive for a number of days, with the Standard, Bulk or Expedited retrieval option. The inspector shows whether a restore is running and until when the restored copy can be read.
- An account can send requests as requester pays, to read and write buckets whose owner bills the requester, and can use its own proxy or no proxy instead of the one in Settings. On the command line: `--requester-pays` and `--proxy`.
- CloudFront distributions can be enabled and disabled from the CloudFront view, after a confirmation.
- Upload rules accept a storage class that is not in the list, for services with their own class names.

### Changed

- Signed URLs are copied as confidential clipboard content, so Windows clipboard history, macOS Universal Clipboard and clipboard managers that honour the mark do not keep them.
- On macOS, transfers keep their full speed while the window is hidden.

### Fixed

- A copy or move that failed before its first object, for example because the source account no longer existed, reported "Copied 0 items" instead of the error.

## [0.6.1] - 2026-11-11

### Fixed

- Switching buckets while editing object tags could apply the old tags to an object with the same key in the new bucket. Leaving the object now clears the unsaved tags.
- Saving accounts in two open instances could discard another instance's changes or restore an obsolete credential reference. Account writes now preserve the latest saved accounts and credentials.
- Moving onto an object with identical contents but different properties could delete the source and lose its metadata or tags. The source is now kept when the destination's properties differ.
- Invalid or overflowing day values for `multipart abort --older-than` could abort recent uploads. These values are now rejected before any upload is aborted.
- An upload conflict could be reported as a successful retry when another object had the same size and metadata but different contents. The stored contents are now checked before reporting success.
- Changing a setting back while its previous save was pending could leave a different value on disk. Saves now follow the order of changes.
- Reopening Multipart uploads or CloudFront could show results from the previous account or bucket. Old requests no longer replace the current view.
- Finishing an earlier bucket creation, account save or CloudFront invalidation could close or change a newly opened dialog. The new dialog now keeps its state.
- Finishing a tag save could discard edits to another object or edits made after pressing Save. Those drafts are now preserved.
- Finishing a header save, rename, storage class change or version restore or deletion could discard unsaved header or tag edits to another object, or edits made while it ran. A finished rename also moved the selection away from the object you had picked meanwhile. The other object's edits and selection are now kept, and the changed object shows its new values without losing your edits.
- Saving MIME types or a sync job could erase changes typed while the save was pending. Those changes now remain available for the next save.
- Retrying a failed transfer could finish without refreshing the file list or reporting its result. Retried transfers now update the list and recent operations.
- Failed, partially failed or canceled multipart aborts could be reported as fully successful. The notification now reports the actual result.
- Slow CloudFront responses could be discarded by every subsequent poll, leaving invalidations stuck in progress. Polling now waits for the current request to finish.
- The tray's Upload command could remain disabled after returning to a bucket. Its availability now follows navigation.
- A download that failed to create a folder could not be retried after removing the obstruction. The failed folder creation can now be retried.
- Checksum sync repeatedly downloaded unchanged compressed objects. Download comparisons now use the checksum of the stored contents, including objects uploaded by earlier versions.
- On Windows, an upload mirror could preview deletion of remote objects with names such as `CON`, then refuse to run. Remote-only deletion now accepts those object names.
- Public links could misinterpret escaped characters in an endpoint's path. Links now preserve the path's escaping.
- JSON output failures could leave the command line reporting success. The command now exits with an error when it cannot write the output.
- Saving vault secrets in two open instances could lose entries that were reported as saved. Vault writes now keep every saved entry, and an instance whose master password was changed elsewhere asks to unlock again.
- Saving accounts or vault secrets could wait forever while another Pail window or command was stuck saving. The save now gives up after a short wait and says another Pail process is saving settings.
- On macOS, moving two files with the same name to the Trash at the same time could overwrite the first one in the Trash. Each file now keeps its own entry.
- While the window was hidden in the tray, finished tasks such as emptying a bucket or renaming did not send their notification or refresh the list until the window was shown again. They now do so while the window is hidden.

## [0.6.0] - 2026-11-10

### Changed

- The bucket settings dialog is one sheet in one colour: the section list sits on the dialog's own background, separated from the form by a line, and its names line up with the title.
- Selected items in the sidebar, the bucket settings list, the version list and the sync job and upload rule lists no longer have a coloured bar on their left edge.
- The interface no longer animates hovers, selections, switches, check boxes, panels and counts; they change at once. Dialogs, menus and notifications only fade in where they appear, and close at once.
- The context menu of objects is shorter. It lists only what applies to the selected items, groups the copy commands for keys, URIs, URLs and signed URLs under **Copy link**, and shows **Upload files…**, **New folder**, **Refresh** and **Select all** only when you right-click the empty space below the rows.
- Fewer questions before acting. Dragging items onto a folder moves them at once, as cut and paste do. **Restore all in this folder** restores at once. Saving headers for several objects happens when you press **Update N items**. A sync whose preview deletes nothing runs when you press **Run sync**; a sync that deletes files still asks first.
- The divider above the transfers panel is grey while you point at it or drag it, like the other dividers, instead of blue.

### Fixed

- Retrying a move or rename whose copy succeeded but whose source could not be deleted now finishes it. Before, the source stayed, a "name (1)" copy appeared, or the rename failed with "already exists".
- The Permissions and Versions tabs could show the previous bucket's data for an object of the same name, and Versions did not show the version a header save had just made.
- Leaving Sync jobs or Upload rules by the sidebar, the command palette or an account switch threw away unsaved edits. They are now kept until you come back.
- Changing only the proxy password took effect only after a restart.
- With the encrypted vault, a long transfer could let the vault lock itself, and the transfers queued behind it failed with "the encrypted vault is locked". The vault no longer locks while transfers run or wait.
- CloudFront invalidation from the browser now escapes object keys, so keys with `%`, `?`, `#` or `*` invalidate the right object instead of another one or an error.
- In Chinese, moving a bucket's contents said "copied", and a failed move said "copy failed".
- A signed URL generated just before its dialog was closed could show up in the dialog opened next, for another object.
- With every selected row hidden by the folder filter, Delete, Copy, Cut and Download looked enabled and did nothing.
- In the account dialog, Test connection showed no progress or result after a failed save, and its result stayed after the tested settings were changed.
- After switching accounts, a bucket with the same name opened showing deleted items.
- An account that lost its secret kept its old bucket list beside the "enter the secret" message.
- An object whose name starts or ends with a space was renamed without that space when its name field was left unchanged.
- A failed switch of the secret storage could leave the vault unlocked with no automatic lock.
- Moving local files with long Chinese or other non-ASCII paths to the Recycle Bin was refused as too long.
- Error messages written to the log are redacted before they are shortened, so a secret at the cut can no longer leak in part.
- ZIP files made by upload compression rules carry the files' own dates instead of 1979-11-30.
- `pail sync --job NAME --no-rules` ignored `--no-rules`.
- Listing unfinished multipart uploads of an empty folder failed with "access denied" for a key limited to that folder.
- `pail versions s3://bucket/key` printed nothing; it now lists the versions of that key.
- With stdin redirected from NUL or `/dev/null`, a command that needs confirmation exited 1 after printing a question instead of exiting 2.
- `pail sync` into a local folder that does not exist created it before the plan was shown, and `--dry-run` failed on it.
- A run whose items were all skipped or failed exited 1; skipped items count as success, so it now exits 3.
- The usage of `pail du` showed the path as optional; it needs a bucket.
- The Windows desktop app showed version 0.1.0.0 in its file properties.
## [0.5.3] - 2026-11-10

### Added

- Accounts can name their buckets. When an access key may not list the buckets of the account, or may only use one folder of a bucket, enter the buckets in **Buckets** of the account dialog, as `my-bucket` or `my-bucket/reports/`, or pass `--bucket` to `pail account add`. The connection test then lists those folders instead of the buckets, the sidebar and `pail buckets` show the named buckets, and each opens in its folder. The path bar starts at that folder, and **Download bucket…**, **Copy contents to…** and the other whole-bucket actions of the sidebar cover only that folder. When the service refuses to list the buckets, the sidebar offers **Name buckets…**. Thanks to @xjetry for contributing this in [#7](https://github.com/DejavuMoe/Pail/pull/7).

## [0.5.2] - 2026-11-09

### Changed

- The window stays more responsive while many objects are selected, such as every object in a large folder.

### Fixed

- Closing the New Folder dialog while a folder was still being created, then opening it again, could close the new dialog or show the earlier error in it. The reopened dialog now stays as you left it, and the earlier result shows as a notification.

## [0.5.1] - 2026-11-08

### Added

- Quit when closed and idle. With the tray icon showing, turn on **Settings › Appearance › Quit when closed and idle** (or `pail settings quit-when-idle on`) and closing the window quits Pail when no transfer is running. While a transfer runs, closing the window still keeps Pail in the tray. It is off by default.
- A drop hint under short folder listings. When a folder's items leave empty space below the list, "Drop files here to upload" shows there.

### Changed

- In a narrow window, the folder filter folds into a search button so that the folder path stays readable. Click it or press `Ctrl+F` to open it; it folds again when you leave it empty.
- In a narrow window, the object list shows Name, Size and Modified in full without scrolling sideways.
- The toolbar shows Download, Copy, Cut, Rename and Delete only while something is selected, and Paste only while there is something to paste. These buttons now come after Refresh.
- The transfers strip at the bottom of the window appears with the first transfer. The upload and download counts in the status bar open the transfers panel.
- The status bar shows the item count and the selection. The account name stays in the sidebar and the region in the inspector.
- The bucket list shows a bucket's region only when it differs from the account's region. Hover a bucket to see its region.
- The TOOLS group in the sidebar can be folded by clicking its heading. Pail remembers the choice; the tool that is open stays visible.
- Sync jobs and upload rules show one empty page with a single button to create the first item.
- Upload rules hide Save and Manage secrets while no rule is selected and nothing is left to save. The object key field of the rule test fills the width of the window.
- Folders show a dash in the Modified and Storage class columns, as they already did in Size.

## [0.5.0] - 2026-11-06

### Added

- Recent operations. Click the time in the status bar to open a list of the latest operations: loading the bucket list, opening a folder, uploads, downloads and deletes. Each line shows whether it succeeded, failed or was canceled, how long it took and when it ended. The status bar itself still shows the last successful one. The list is kept in memory and is empty again after you quit Pail. **Settings › Diagnostics** sets how many operations it keeps (100 by default, up to 1000) and whether it is kept when you switch account (by default it is cleared).
- Accounts and the encrypted vault on the command line. `pail account` adds, edits, shows, tests and removes accounts. It asks for the secret access key without echo, or reads it from stdin with `--secret-stdin`, and never prints it. `pail vault` creates the encrypted vault, changes its master password, moves the secrets between the vault and the system keychain, and resets a vault whose password is forgotten.
- Object commands on the command line. `pail stat` shows an object's properties, `pail cat` writes its bytes to stdout, `pail mkdir` creates a folder and `pail du` totals the size below a prefix. `pail tags`, `pail acl`, `pail props` and `pail storage-class` read and change tags, ACLs, headers, metadata and storage classes.
- More administration on the command line. `pail bucket alias` sets a bucket's display name, `pail multipart` lists and aborts unfinished multipart uploads, `pail sync job` lists, adds and removes saved sync jobs, `pail cloudfront` lists distributions and invalidates paths, and `pail settings` reads and changes the desktop app's settings. `pail help COMMAND` prints the usage of one command.

### Changed

- Selecting every item of a folder with thousands of objects, and loading such a folder, no longer make the window stutter: the questions Pail asks about the selection on every redraw are answered without sorting it, and while a large folder is still loading the list is rebuilt a few times a second instead of after every page.

### Removed

- Automatic migration of data from Pail's name before its first release, `openS3`: the `openS3` configuration folder, the `openS3` keychain entries, `opens3-vault` vault files and `opens3-*` object metadata are no longer read. Releases of Pail never used that name.
- `pail-desktop --demo` is no longer part of the release builds, which also makes the programs smaller. Developers still get it by building from source with `-tags pail_demo`.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Downloads from servers that ignore range requests, such as some NAS devices, no longer fail with "EOF" once the file is larger than one part. Pail now downloads such a file over a single connection.
- Canceling a download from such a server shows "canceled" again, not the error "the service ignored the Range header".

## [0.4.2] - 2026-11-05

### Added

- Bucket aliases. Right-click a bucket and choose Set alias… to show a name you recognise in the sidebar, the path bar and the command palette. The bucket is not renamed: the dialogs that act on a bucket, links and the command line keep its real name.
- Proxy server. **Settings › Network** sends the requests of all accounts through a proxy: choose HTTP, HTTPS or SOCKS5, enter the host and port, and optionally a user name and password. The password is kept in the system keychain or the encrypted vault, with your other secrets. Addresses on your own computer connect directly. Leave it on From environment to use the `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` environment variables as before. The command line uses the same setting.
- The status bar shows how long the last operation took: loading the bucket list, opening a folder, an upload, a download or a delete.

## [0.4.1] - 2026-11-04

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Folder sizes: Calculate size and Calculate folder sizes were greyed out once a size had been calculated, so you could not measure a folder again after its content changed. They now stay available and measure the folder again.

## [0.4.0] - 2026-11-02

### Added

- Folder sizes. S3 stores no size for a folder, so the Size column shows "–" until you calculate it. Right-click one or more folders and choose Calculate size, or use the Calculate folder sizes button in the toolbar to size every folder shown. The size counts the current objects under the folder; older versions, delete markers and incomplete multipart uploads are not counted. Very large folders take a while, and a failed calculation can be retried. The inspector shows the object count and size of a selected folder. Sorting by Size orders folders by their calculated size.
- A tray icon: the notification area on Windows, the menu bar on macOS and the system tray on Linux. Closing the window hides it and Pail keeps running so transfers can finish; choose Quit Pail from the icon's menu to quit. The menu shows the transfer progress and offers Open Pail, Show transfers and Upload files. While the window is hidden, completion messages arrive as system notifications. Turn the icon off under Settings › Appearance to quit on close as before. On Linux the icon needs libayatana-appindicator3; without it, closing the window quits.
- Starting Pail a second time, or clicking its Dock icon on macOS, brings the existing window back instead of opening another copy.

### Changed

- The window opens with its content already drawn on every platform.
- The toolbar shows only icons when the window is narrow, including at the smallest window size.
- macOS: lower CPU and power use while idle.
- Windows 11: menu labels are no longer cut off at high display scaling.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- macOS: the app icon is no longer larger than other apps' icons in the Dock and Finder.

## [0.3.3] - 2026-10-31

### Changed

- Screen readers announce the Theme, Language and account choices in menus as a group of options with one selected, instead of as separate check boxes.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Windows: while you resize the window, its content no longer shows enlarged and cut off at the right and bottom, and newly exposed edges show the background colour instead of black.
- Windows: with "Show accent colour on title bars and window borders" on, no accent strip appears at the top of the window.
- Windows: short Chinese labels are no longer cut off with an ellipsis.
- macOS: ⌘C, ⌘X, ⌘V and ⌘A copy, cut, paste and select objects when no text field has the focus.
- macOS: the window no longer shakes while you drag it by the toolbar or the sidebar header.
- Linux: closing the window with its own close button no longer crashes the app, and a quick touchpad tap no longer leaves the pointer stuck pressed.

## [0.3.2] - 2026-10-26

### Added

- The object table has a check box on each row and a select-all box in its header. With two or more items selected, a bar under the table shows their count and size and offers Download, Copy, Cut, Delete and Clear selection. Esc clears the selection.
- Drag down the check boxes to add the rows you pass to the selection, or drag from the blank space below the rows to select them with a rectangle. Hold Ctrl (⌘ on macOS) while drawing the rectangle to keep the current selection. A click in the blank space clears the selection.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Large upload and download batches now report their full result even after older tasks leave the history, so an early failure is no longer hidden.
- Skipped files no longer count as uploaded or downloaded in completion notifications.
- Command-line summaries no longer undercount bulk operations with more than 10,000 results.
- Saved sync jobs select their own account when several accounts are configured.
- Upload mirrors preserve remote objects below skipped local directory links, allowing the remaining sync actions to run.
- Skipping an existing compressed upload no longer compresses the source or asks for its ZIP password.
- The command line respects `--` before paths beginning with a dash.

## [0.3.1] - 2026-10-23

### Added

- Image previews in the inspector can be zoomed up to 8 times with a touchpad pinch, Ctrl and the mouse wheel, or the zoom buttons. A zoomed image pans by dragging or scrolling; double-click it to fit the panel again.

### Changed

- Sorting large object lists uses less temporary memory for names containing ASCII uppercase letters.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Completed tasks no longer retain their data after being evicted from the task history.

## [0.3.0] - 2026-10-21

### Added

- While tasks are queued or running, the taskbar button on Windows (the Dock icon on macOS) shows their combined progress.

### Changed

- Each notch of the mouse wheel now scrolls smoothly over a short moment instead of jumping. Touchpad scrolling is unchanged, and with the system "reduce motion" setting on, the wheel scrolls at once.

## [0.2.0] - 2026-10-20

### Added

- Dialogs, the command palette, menus and toasts now animate in and out. Buttons and list rows fade on hover, the transfers panel opens and closes smoothly, and progress bars and counts change gradually.
- With the system "reduce motion" setting on, nothing moves or scales. Only colours and opacity fade.

### Changed

- Release archives contain only the executables, the platform launch files and the license. The READMEs stay in the repository and the online documentation.
- On Windows and Linux, the context menus of objects and buckets and the menus of the Upload, account and "⋯" buttons are drawn inside the window instead of as system menus. They show command icons and shortcuts, and open submenus on hover or with the arrow keys. They can be used entirely from the keyboard, and Shift+F10 or the menu key opens a context menu below the current row. macOS keeps the system menus.
- Dialogs, the command palette, select popups and toasts share one look. The current choice in a list is marked with a check and bold text instead of a blue fill, and shortcuts are drawn as key caps.
- "Select all" uses a double-check icon so it is not confused with the check that marks the current choice.

### Fixed

- The counts at the bottom of the window no longer jitter. While a folder is loading, its item count changes at once instead of rolling with every page, digits no longer spill above the status bar, and the collapsed transfers strip rolls each of its three counts separately.
- Inspector: the standard header labels (Content-Type, Cache-Control and so on) showed only an ellipsis next to the "?" icon. They now show the full name unless the panel is too narrow.
- Resizing the window no longer makes the search box, toolbar labels, path bar or object table columns lag behind or flicker.
- The sidebar and the inspector keep the width you set when the window is narrower than 1100 px.

## [0.1.0] - 2026-10-20

First release of Pail.

### Added

- **Desktop app** (`pail-desktop`) for Windows, Linux and macOS: sidebar with account switcher and bucket list, breadcrumbs, a sortable multi-select object table with automatic paging, search, flat view, inspector, transfers panel, status bar, command palette (`Ctrl/⌘+K`), context menus and shortcuts, light and dark themes, English and 简体中文, and a `--demo` mode that runs on an in-memory S3 server.
- **Accounts**: any number of AWS and S3-compatible accounts (custom endpoint, region, path-style, access keys, AWS profile, default credential chain, anonymous, AssumeRole), a connection test and a checksum mode per account. Tested by hand on Amazon S3, Cloudflare R2, Wasabi, MinIO and a self-hosted VersityGW.
- **Browsing and preview**: bucket and folder navigation, JSON, CSV, XML, text, image and hex preview, and copying the key, URI, URL or presigned URL.
- **Transfers**: upload and download files, folders, versions and whole buckets, with drag and drop. Uploads, downloads and other tasks run in separate queues with configurable limits, and can be cancelled and retried. There are five conflict policies, large files are transferred in parts, and a download appears at its final path only after it has been verified.
- **Object management**: copy, move and rename within a bucket or across buckets; bulk delete with a result for each item; edit headers, metadata, tags, ACL, storage class and server-side encryption (SSE-S3, SSE-KMS, SSE-C), then check the result; a MIME type table.
- **Versions**: list versions and delete markers, restore a version or deleted keys, download and permanently delete several versions.
- **Buckets**: create, delete and empty; copy, move or download a whole bucket; 14 bucket settings as forms or JSON; list and abort incomplete multipart uploads.
- **Sync jobs**: upload, download and mirror, with a preview, three compare modes and exclude globs. Local deletions go to the OS trash.
- **Upload rules**: headers, storage class, encryption and compression (GZIP, ZIP, AES-256 ZIP with levels), decoded again on download.
- **CDN domain per account** (a base URL or a `{bucket}`/`{key}` template, with an optional bucket list), a presigned URL dialog, and CloudFront distributions and invalidations for AWS accounts.
- **Command line** (`pail`): `accounts`, `buckets`, `ls`, `cp`, `mv`, `rm`, `mb`, `rb`, `presign`, `url`, `versions`, `restore`, `sync` and `vault status`, with JSON output and fixed exit codes. It shares accounts and sync jobs with the app. See [docs/cli.md](docs/cli.md).
- **Compatibility with openS3**: an existing `openS3` configuration folder and keychain entries are migrated automatically, and older vaults and `opens3-*` object metadata are still read.

### Security

- Secrets are stored in the OS keychain or in an optional encrypted vault with idle auto-lock, not in configuration files.
- The diagnostic log is off until you turn it on. It redacts URL query strings, Authorization headers, signatures and known secret values.
- Every destructive or bulk action shows its scope and asks for confirmation.

### Known limitations

- The macOS app was run by hand on Apple silicon and Intel Macs. It has no developer signature and is not notarized, so before the first launch run `xattr -dr com.apple.quarantine` on the downloaded app.
- AWS AssumeRole and CloudFront have not been tested against a real AWS account.
- SSE-S3, SSE-KMS and SSE-C uploads, and moving local files to the real OS trash during a sync, have not been checked end to end.
- A proxy that decompresses gzip responses makes the size of a gzip-encoded object differ from what the server reports. Pail refuses such a download and writes no file.
- `size_time` sync can miss an edit that keeps the file size. Checksum sync transfers objects again when they have no `pail-sha256` metadata.
- Task titles and the command line are not translated.
