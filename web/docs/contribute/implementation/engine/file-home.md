---
sidebar_position: 11
id: file-home
title: "The file home (core/change/filehome)"
description: "The change service's file home. It keeps each document as a file, stages an edit beside it, and commits by renaming the staged file under an advisory lock. When the file moved, it applies the edit again."
keywords: [core/change/filehome, file home, advisory lock, staged write, rename, change service, edition file, implementation note]
architecture:
  - ../../architecture/engine/the-change-contract.md
  - ../../architecture/engine/processing-engine.md
---

# The file home: `core/change/filehome`

Implements [the change contract](../../architecture/engine/the-change-contract.md) and [the processing engine](../../architecture/engine/processing-engine.md).

The file home is the home of the change service ([the change contract](../../architecture/engine/the-change-contract.md)) for documents kept as files in a working tree. This note covers these topics:

- how the home locates a document;
- how a stage reads and writes it;
- how the home adds and removes blocks;
- how it handles a bilingual file;
- how a commit settles against other writers;
- how editions are joined and written, both editions in their own files and editions the workspace home keeps until their file exists;
- how the home commits a document that a run produced whole;
- the tests that check the home against the contract.

## Locating a document {#locating-a-document}

`filehome.New(layout, options)` builds the home over a `Layout`. The layout resolves a reference into a `filehome.Doc`, which contains:

- the canonical reference;
- the file on disk, or the archive and its member for `container!entry`;
- a `Binding` that opens the format's reader and writer, each configured for the document;
- the source locale and encoding;
- whether the format stores editions in the file;
- a function that returns the file path of each edition kept in a separate file.

`filehome.DirLayout` serves a directory with no `kapi.yaml`. References resolve under its root with `filehome.ResolvePath`. It rejects a path that leaves the root, and it confines an archive member to an archive under the root. The format is the one detection finds.

The kapi host supplies a project layout (`host/changes.go`). It reads each source file with the format and configuration that its content item declares. It maps each target file back to its source and locale. It finds a source's target files through the project manifest's target template. A reference to a source file resolves directly, through the rule that finds the item claiming a path (`ProjectContext.ResolvePaths`). Locating a source file therefore costs the same in a project of any size. The service expands the project manifest's content patterns once, and only for a reference that is not a source file, such as the file of a translation.

The layout's source locale is the one its caller passes (`ChangeServiceOptions.SourceLocale`), else the project manifest's. The MCP server resolves it per call, because one server serves several projects. A source code file whose comments kapi reads, and that no format reads, is rejected as `unsupported` with the capability `comment`.

## Staging an edit {#a-stage}

`Session.Stage` makes one pass over the document:

1. It hashes the file (`sha256:` over the bytes on disk; for an archive member, over the whole archive). Then it hashes each separate file of an edition that the change addresses. Every file is hashed before it is read. A writer that commits between the read and the commit therefore leaves the file at a digest other than the recorded one.
2. When the change adds or removes blocks, the format's writer writes those edits first, and the rest of the pass reads the result (see [Adding and removing blocks](#adding-and-removing-blocks)).
3. It joins those editions to the document (see below).
4. It reads the document through the binding's reader with the writer's skeleton store wired. Every read path of the service uses this same read, so an edit addresses the same blocks that the write receives. A read that writes nothing wires a store that keeps nothing (`format.NewWiredReadSkeleton`), so it creates no file. A block that the reader left without a language gets the document's language. Its own edition is then addressed by that language as well as by the empty edition key.
5. It passes every block to the service's editor. The editor applies the operations addressed to the block and reports the editions it changed.
6. When the change writes the document's own file, the same format's writer writes the result into a temporary file beside the document (`atomicfile.StageWithParents`). The temporary file gets the document's mode, the symlink is resolved, and the bytes are hashed as they are written. A writer that re-reads the original gets the document's path. A writer that needs the original bytes gets them.

When the reader and the writer both stream (`format.StreamingReader` and `format.StreamingWriter`), and the writer needs no copy of the original, the read and the write run concurrently through a streaming skeleton store. Neither the input nor the block stream is kept in memory whole. Any other pair reads every part and then writes them. The editor keeps only the blocks it changed. A pass that changes nothing in the document's own edition discards the temporary file and reports the file as read.

The service compares each changed edition with its staged file. If the stage leaves an edition's file byte for byte unchanged, the format has no place for that edition there. The service rejects the operation as `unsupported` and does not report it as applied.

For a preview with `Set.WithContent`, the service reads the staged bytes of each file back (`ContentStaged.Content`). `kapi fix` compares them with the file (`keepsOtherBytes` in `host/fixbytes.go`). The comparison reads the two files itself and uses no code of the format's reader or writer, so it also finds an unwanted change that a fault in a writer causes.

After a pass that changed the document's own file, or the existing file of an edition, the home checks with the writer whether the file can be edited in place (`format.CheckEdit`). If the writer returns a `*format.EditRefusedError`, as the OpenXML writer does for a Word file with tracked changes, the service rejects the document's operations as `unsupported` with the writer's capability and reason. A file written from the document's skeleton (`Options.Materialize`) is not checked.

An archive member is read from its bytes and written to a buffer. The result is spliced into a copy of the archive (`container.Transform`) staged beside it, with every other member copied unchanged. Two members of one archive in one change set are rejected as `invalid`, because each would stage a copy of the archive from what it read.

## Bilingual files {#a-bilingual-file}

A format that stores its translations in the document, such as PO, XLIFF or TMX, keeps one translation per language. An edition with a tone or a channel has no place in such a file and is rejected as `unsupported`.

Some readers model a translation only when they receive its language. For example, a PO catalog's `msgstr` reads as the French edition only when the reader is given `fr`. The layout supplies it as `Doc.TargetLocale` (the host takes `--target-lang`), and every pass over the file passes it to the reader and the writer. Without it, a read does not show the catalog's translation as an edition. An edit of it changes no byte, so the service rejects it.

An XLIFF, PO or Qt Linguist file records its language itself (`format.TranslationLanguages`). When that is another spelling of `Doc.TargetLocale`, as `de-DE` is of `de` (`format.SameLanguage`), the reader stores the translations under `Doc.TargetLocale`, and otherwise under the language in the file. An edit of the file keeps its spelling. The writer never gets a translation into another language than the file's (`keptLanguage`), because it would write that translation over the one in the file. The read-back below then rejects the operation. An XLIFF 1.2 document has a language per `<file>`, so the pass compares each block with the `<file>` that contains it.

In a project, a bilingual source whose collection sets a target contains no translation of its own. The host's layout gives it one file per edition and no `TargetLocale`, whatever language the caller passed. For example, with target `po/{lang}.po`, the French of `po/en.po`, or of the template `po/messages.pot`, is read from and written to `po/fr.po`.

When a stage sets or removes a translation in the file, it reads the staged bytes back through the format's reader (`verify`) and compares each of those translations. It rejects an operation as `unsupported` in three cases:

- The file does not contain the translation that was set. The capability is `edition`, and the message contains the language the file has instead. An empty translation is no such case, because most formats read it as none.
- The translation still reads as it did before, and the change gave it other content.
- A removed translation is still there. The capability is `remove_edition`.

A translation that reads back in another form than it was given, such as a code in the file's own spelling, is written. The other translations of the change set are `not_applied`, as after any rejection. A translation kept in a separate bilingual file (`fr/messages.po`, or `x/fr.xlf` under a target template) is read back from that file in the edition's language (`verifyEdition`). An archive member is read back from the bytes written for it.

A removal leaves a unit that reads as untranslated. A PO catalog gets an empty `msgstr`, and an XLIFF unit loses its `<target>` or keeps an empty one. The writers of these formats never put the source in the place of a translation.

## Committing {#a-commit}

`Staged.LockKeys` returns the lock file of every file the stage reads or changes, and `Staged.Lock` takes one. The service takes the locks of every document in a change set in key order. Then it calls `Staged.Settle` on each document, which hashes each file again.

- If every file still has the digest the stage read, the staged files are renamed unchanged.
- If a file moved, another kapi process committed first, or a person saved it. The home repeats the stage's pass under the locks, over the files as they are now, and the editor starts again from the beginning. If the new content breaks an operation's `if_match`, the operation is rejected as `stale` with the content found, and the change set is rejected. Otherwise the new result is staged, the service runs its checks over that pass, and the files are hashed once more. A file that moved during that pass as well is rejected as `doc_changed`.

`Staged.Commit` renames each staged file onto its target and marks it written. If a rename fails after another one succeeded, the result is `partial` and lists the files written. `Staged.Release` removes the staged files and drops the locks. The service releases the locks after it applies the change set's decisions and asset operations and records the change. The service settles every document of a change set before it commits any. A rejection at settle time therefore leaves every document unchanged.

The lock is `core/storage/filelock`. It uses `flock(2)` on Unix and `LockFileEx` on Windows, on a separate lock file named for the file's resolved path. Two links to one file therefore share one lock. The browser build has neither call and runs one process. There, every lock on one path takes one mutex of the process. Two calls that a page starts at once take turns at the commit, as two processes do natively.

Every lock file is under `locks` in the user's data root, named for the file it protects (`filehome.LockFile`). No caller can set another directory. Every writer of a file takes the same lock file, whatever route it uses: inside a project or outside one, a change set, a flow run, an agent's write or `ksed -i`. Every kapi process of the user, and every program built on the framework, therefore excludes the others on that file, whatever their temporary directory.

The lock file name is the file's canonical path. A link is resolved to its target. For a file that does not exist yet, the path starts at its nearest existing directory, resolved. The commit that creates a file and a later commit that replaces it therefore take the same lock. The path is case-folded and converted to Unicode normal form C. Different spellings that resolve to one file on a case-insensitive or normalization-insensitive file system therefore take one lock. On a file system that distinguishes them, their writers wait for each other without need.

For a project, the host passes `Options.PrepareLocks`. The home runs it once, before it first opens a lock file. It creates the checkout's state directory and opens the project's recorder. If the recorder cannot be opened, the commit stops before anything is written. A read takes no lock, so it leaves the project unchanged.

The home creates the lock directory with mode `0700`. It rejects a link, a directory another user owns, and a directory that group or other users may write to. A commit sweeps the directory at most once a day and removes lock files unused for 30 days. Each sweep looks at a bounded number of entries and starts where the last one stopped. The sweep takes the lock on a file before it removes that file. If a writer waited for a lock on a file that the sweep removed, it opens the path again and takes the lock on the file it finds there (`filelock.Acquire`, `filelock.Sweep`).

A lock is held per open file. A goroutine that started a commit of a file it is already committing would wait for itself. `filelock.Acquire` rejects that case at once and reports the file. Another goroutine of the process waits for the lock, as another process does.

The lock orders kapi's processes on one machine. An editor that saves between the second hash and the rename causes a conflict the lock cannot detect. The next read finds the change.

When `Options.BackupSuffix` is set, `Staged.Commit` copies each file it replaces before the rename. The copy goes to the file's path with the suffix appended, with the file's mode. The copy is made under the lock, after the home confirms that the file contains what the stage read. The backup therefore contains the bytes the change was applied to. A file that the change creates gets no backup. `kapi apply --in-place=.bak` and `ksed -i.bak` set this option.

`Options.BeforeSettle` is called after a stage and before its first lock is taken. A test sets it to stop two writers at a barrier once both have staged against the same content. `TestFileHome_PreparesTheLockDirectoryOnlyToCommit` reads a document and finds no lock directory. It then commits an edit and finds that `PrepareLocks` was called first.

## Editions in files of their own {#editions-in-files-of-their-own}

In a project, the German edition of `docs/guide.md` is a file set by the project manifest's target template, read monolingually: its blocks contain German as their own content.

The layout can mark a file `EditionFile.Bilingual`, for example a PO catalog `po/de.po` beside the catalog `po/en.po`, or a Qt Linguist file. Such a file is a translation catalog in its own right. It is read with the edition's language, its blocks contain German as their translation, and a unit without a translation has no edition.

A file of a multilingual format, such as TMX or an Xcode string catalog, is also marked `EditionFile.Multilingual`. Several editions can be in the same file. When the file is written from the document's skeleton, each block keeps what its partner in the file has in every other language (`format.KeepTranslations`). `Home.Languages` gives a flow the same partners, and the flow does the same for the file it writes. When two languages of one flow go to one file, the first commits. The second finds that the file has changed and applies its operations to it through the change service.

When a change addresses an edition kept this way, the stage first reads the document once to get each block's key and translation-invariant address. Then it reads the edition's file and pairs its blocks with the document's blocks. (A read that joins editions reads the document once and keeps its blocks while it pairs them.) Pairing goes in this order:

1. by key;
2. by address, where a heading is written as its own identity, so a section pairs across languages;
3. by position, when both files have the same number of blocks.

A layout with more information sets `EditionFile.Pairs`, and its pairs replace the order above for the translatable blocks. The host's layout does (`editionPairs`, through `state.PairTranslations`, see [Following a text](../context/decision-ledger.md#following-a-text)). `Pairs.At` gives each block of the file its block in the document, `Pairs.Guess` marks the guesses, and `Pairs.Rebuild` states whether the file can be written from the document again. The host sets `Rebuild` for a file in the document's own format that counts its texts or has items of a list, when no pair is a guess.

Some monolingual files put all keys under a root named for the language. For example, a Rails catalog has `en:` in the document and `de:` in the German file. Such a file pairs by key below the root, so a translation missing from one file leaves the rest paired. While the editor processes each document block, the block gets the edition from its partner. The edition is removed again before the document's own writer receives the block.

An edition the editor changed is written to its file:

- When the file exists, it is read through its own skeleton and each partner's content is replaced. In a bilingual file, the translation is written in the edition's language. Every other byte of the file stays, such as a comment, a header, or a section that only that file has.
- A translation created for a block that has no partner in a monolingual file is written as a separate block. The format's writer adds it to the staged bytes (`restructureEditionFile`, through `format.StructureEditor.EditStructure`, the same call `insert_block` makes). The new block uses the key form of the file (`translateKey`, so a file under `de:` gets the key under `de:`). It goes after the partner of the document's nearest earlier block when that partner is in the same mapping. Otherwise it goes before the nearest later one on the same terms. Otherwise it goes last in the mapping its key points to. The staged bytes are read back. If a block reads differently from what was given, the operation is rejected (`verifyCreated`). In a bilingual file, or a format whose writer adds no block (Markdown, HTML), writing it means writing the file from the document's skeleton. The stage does so under `Pairs.Rebuild`: each block gets the edition the change gave it, else its partner's, else the document's own text. Otherwise the edit is rejected as `unsupported` with the block's key.
- A change is rejected as `unsupported` where it would write or copy a guess (`joinedEdition.guessed`). In place, that is a changed block whose partner is a guess, or one without a partner beside a guess. In a file written from the skeleton, it is every change, unless the change set gives a translation of each text without a sure partner. `editionEdits` rejects the removal of a guessed partner, and a new block beside one. A read marks the edition for a caller in the process (`change.EditionRead.Guessed`). The reply does not include the mark.
- When the file does not exist yet, it is written from the document's skeleton with the writer set to the edition's locale. The file records that language, also when the document records another (`format.WriteInLanguage`). Blocks without a translation fall back to the document's own text, as `kapi merge` writes a target file. The file's directory is created at commit time, so a preview, or a change set rejected after the stage, leaves no directory.
- A removal (`remove_edition`) from a monolingual file takes the partner block out of the file, because the block is the translation. The staged bytes are read back through the file's reader, and each block is found there by its key. (An edit beside the removal can make the reader skip an earlier block, such as a YAML value written as a number, which moves every block after it.) The format's writer removes the block (`restructureEditionFile`, the same call `delete_block` makes), and the result is staged. For a format that keeps one edition per file, `change.BaseOps` lists `remove_edition` only where its writer declares `delete_block` (JSON, YAML, ARB). No file is deleted. A JSON translation whose last key is removed is written as `{}`.

Some removals and creations are impossible for the writer: a YAML sequence item, addressed by its position; a key whose value reads as no block; any block of a format whose writer adds none. In these cases only that operation is rejected, as `unsupported`, with the block and the file in the error. The stage passes the rejection to the service's editor (`change.EditionRefuser`) and returns `change.ErrRefused`. Every other operation of the change set is then `not_applied`, blocked by it, in the same way as for a rejection during the pass. The read-backs of a bilingual file reject a removal the same way.

`Options.Materialize` writes every edition file that a change writes the second way: from the document's skeleton, whether or not the file exists. Each block gets the edition the change gave it, else the content of its partner in the file, else the document's own text. The file then follows the document's structure. A block the document gained since the file was written gets its edition. A block or a comment that only the file contained is removed.

A monolingual file whose blocks no longer pair one to one with the document's is written this way even when the change set changes no content in it. If the write produces the bytes the file already contains, it is dropped, and the file is reported as unwritten. A bilingual file that still pairs one to one is written the first way, so its header (its language, its plural rule) and its comments stay. Once the document gains or loses a unit, the bilingual file is also written from the document's skeleton, together with the document's header. It keeps its own spelling of its language. When the file contains translations into another language, every change of it is rejected instead (`languageOf`), because such a write would replace all of them. A file with a guessed pair is not written this way by a change set that changes no content in it. `kapi merge`, its materializing form and `kapi pull` build their service with this option, because each writes a whole translation. The other surfaces edit a translation in place.

An edition without a file yet, such as the drafts of a locale that is not delivered yet, is kept by a `filehome.Keeper`, the workspace home (`core/workhome`). The layout marks it `EditionFile.Kept`, with its `Path` set to the file a delivery will write it to. The stage joins the kept edition to the document (`Keeper.Edition`, each block's edition by the document's block key), in the same way as an edition file. It passes the editions the editor changed to the keeper as one `filehome.KeptWrite` and stages no file.

The commit lock is the lock of the file the edition will be delivered to, so a delivery and a write to the kept edition take turns. `Keeper.Commit` stores the write only while the edition's head is still the token the stage read. At the same time it appends the change's record, which the service passes through `change.RecordingStaged`. A kept edition commits before any staged file is renamed, so a rejection there leaves every file unchanged. If the head moved before the settle, the stage's pass runs again. If it moves after the settle, the change set is rejected as `doc_changed`. The result reports the workspace home for that edition.

A reference to the edition's own file (`{"doc": "i18n/de/guide.md", "block": "installieren/p"}`) resolves to the document and the edition. The block key used in the German file is translated to the document's key through the same join (`change.EditionKeyResolver`). When the document has another block under that key, the resolver returns `ambiguous` with both blocks. An operation, a read of specific blocks and a history query are all rejected with it. A read with `file_keys` addresses its blocks by the file's own keys, so it is never ambiguous: Kapi Desktop's file preview sets it. A key whose text the source no longer has is `not_found`. Results echo the canonical reference. A read of the German file shows the German edition as each block's own content.

## Adding and removing blocks {#adding-and-removing-blocks}

A session is a `change.StructuralSession`. It lists the structural operations that its document's writer, configured for that document, can write (`format.StructuralOps`). `filehome.Formats` reports the list that a built-in format's writer declares with its defaults. Describing a document, listing its blocks' operations in a read, and `Apply` all use the session's list. A stage whose `Want` is `Structural` begins with `restructure` (`structure.go`):

1. It joins the editions the change set needs: every edition a removed block may have, from `DocInfo.Derived`, and every edition a new block specifies. It reads the document and passes each block to the service's editor (`change.Restructurer.Locate`). The editor checks each operation against those blocks and returns the edits in change-set order.
2. It reads the document's file, and the format's writer (`format.StructureEditor.EditStructure`) makes every edit in it. A removed block is located as its reader read it. A new block goes beside its anchor, with the content of the document's own edition as its value.
3. It does the same for each existing edition file. A removed block's partner in that file is removed. A new block that specifies the edition goes beside the partner of its anchor. Without an anchor, it goes last in the object or mapping its key points to in that file. Where the file uses its own key prefix (`de.nav.home` where the document has `en.nav.home`), the new key gets that prefix. A new block whose anchor has no partner in the file is rejected as `unsupported` for that edition. If an earlier operation added the anchor and also gave the file its edition, the new block goes beside that added block.
4. It keeps the results in the session's overlay. The rest of the stage reads the overlay in place of the files: the join, the document's pass, and the edition writes. A file that does not exist yet is written in that pass from the edited document, and the new block's edition goes into the materialized file.

When the writer rejects an edit (`format.StructureError`), the operation in the error is rejected. A key in the document with no block (a number, a nested object) is rejected as `invalid`. Anything else is rejected as `unsupported`. When the pass changes no content of a file the edits touched, the staged file is the writer's result itself. Otherwise the pass's writer writes the result with the content edits in it. A structural edit keeps the whole file in memory. The streaming path applies to every other change. When a file moved, `Settle` runs the whole stage again, structural edits included.

## Committing a document a run produced {#a-document-a-run-produced}

A flow, a pull and the delivery of a `kapi up` pass write a whole document, and they commit it through the home too. `Home.Produce(ctx, path, before, write)` stages the output of `write` beside the file at `path` (`atomicfile.StageWithParents`), with the file's mode, and hashes the bytes as they are written. `before` is the file's digest when the producer read it (`filehome.Digest`, empty for a file that did not exist). `Produced.Commit` opens the lock file that the file's change sets use (`Home.lockPath`, the same directory and the same `PrepareLocks`), takes the lock, and hashes the file again:

- If the file still has digest `before`, the staged file is renamed onto it.
- If the file already contains the produced bytes (the run changed nothing, or an identical run committed first), the staged file is discarded and nothing is written.
- In any other case, the staged file is discarded, nothing is written, and `Commit` returns a `*filehome.MovedError` (`errors.Is` `filehome.ErrMoved`) with the file and both digests.

The home has the producer's bytes but not its operations, so it does not apply a moved file again here. The kapi host tracks each document of a flow run. When the file moved, it applies the run's operations through the change service. The service reads the file again under the lock and rejects the operations whose `if_match` fails. `Produced.Release` discards a staged file that was not committed.

A home built with `Options.WriteNothing` stages nothing. `Produce` runs the producer only to compute the digest, and `Commit` writes nothing. `--print-ops` uses this. `Options.WriteUnder` sets a directory where such a home still writes, as any home does: the private draft tree of a printing `kapi up` pass, which its delivery gate reads. A home that only produces documents takes a nil layout, and `Open` on it is rejected.

A change's record (`change.EditionChange.Block`) is a copy of the block as the change left it, including a copy of its set of editions. The home removes the editions it joined from their own files after the writer has processed the block. The record still contains the stamp the change left on such an edition (`TestFileHome_TheRecordReadsAnEditionInItsOwnFileAsTheChangeLeftIt`).

## Preview {#preview}

A preview stages each document and settles none. The service releases every stage after the commit check, so the temporary files are removed and the documents keep their bytes. `Staged.Diff` renders a unified diff of each file it would write, from the staged bytes against the file, when both are text of at most 1 MiB. An archive member is diffed as the member.

## Reported capabilities {#what-the-home-reports}

The home reports the capabilities that the document's writer declares. For an in-process writer, that is the writer's declaration, and the writer itself spells a changed attribute or a new code (`change.WriterCapabilities`). For a plugin format, it is the manifest declaration, and the writer spells those items when it writes (`change.DeclaredCapabilities`).

## Tests {#tests}

- `changetest.Run` is the conformance suite. `TestFileHome_Conformance` runs it on two JSON documents with mode `0640`, a French PO catalog whose translation it removes and creates again, and a JSON document whose French it removes from `fr/d.json` and creates again there. Its interleaving cases run a second sender from `Options.BeforeSettle`. `TestFileHome_RemovesATranslationFromItsOwnFile` removes a nested key's translation from `de/guide.json`, in place and under `Options.Materialize`. `TestFileHome_RemovingEveryTranslationKeepsTheFile` leaves `{}`. `TestFileHome_RefusesARemovalTheFormatCannotWrite` rejects a removal from a Markdown translation and writes nothing. `TestFileHome_ARemovalBesideAnEditTakesOutTheBlockItNames` removes a YAML translation beside an edit that makes an earlier block read as none, in place and materialized. `TestFileHome_AWriterRefusalRefusesTheRemovalAlone` rejects only a sequence item's removal, both alone and beside an edit, which is `not_applied`. `TestFileHome_ARemovedTranslationIsCreatedAgain` removes a translation from JSON, YAML, a YAML file under its language's root and ARB. It checks that every other translation still pairs, and creates the translation again beside its original neighbour. `TestFileHome_ATranslationIsCreatedInAFileWithNoBlockLeft` and `TestFileHome_ACreationTheWriterCannotMakeIsRefused` cover an empty file and a key whose value is a number. The removal cells of the operations matrix (`core/formats/opsmatrix_removal_test.go`) check JSON, YAML and ARB byte for byte, including a translation created again. They check that a YAML sequence item, and every other format with one edition per file, are rejected. `TestFileHome_RemovingATranslationABilingualFileHolds` removes a translation from a PO catalog and rejects the removal from XLIFF 1.2, XLIFF 2 and TMX, writing nothing. `TestFileHome_RemovingATranslationFromItsOwnBilingualFile` does the same where the translation is a separate catalog, and leaves the document's file unchanged. `TestFileHome_ABilingualRemovalRefusalHoldsTheEditBesideIt` rejects only the XLIFF removal, and the edit beside it is `not_applied`.
- `TestFileHome_TwoProcessesEditingDifferentBlocksLoseNoEdit` starts the test binary as two writer processes over 50 rounds. Each stages an edit of a different paragraph of one HTML file and waits at a barrier until both have staged. In a third of the rounds the first writer finishes before the second settles. In another third the order is reversed. In the last third the lock sets the order. Both edits are in the file after every round. Settling without the second pass loses an edit in the first round. The test is skipped under `GOOS=js`, which cannot start a process.
- `TestFileHome_TwoWritersOfOneBlockConflict` stages two edits of one block against the same content in one process. One lands, and the other is rejected as `stale` with what the first wrote. `make test-wasm-stores` also runs it under `GOOS=js`, where only the lock's mutex orders the two.
- `TestFileHome_ALargeEditStaysInBoundedMemory` edits one message of a 100,000-message JSON catalog of about 8 MiB. It asserts that the heap used by the edit stays under 24 MiB. The streaming path uses under 2 MiB, and a buffered round trip of the same catalog uses about 80 MiB.
- `TestFileHome_ADocumentThatMovedOnceIsAppliedAgain` and `TestFileHome_ADocumentThatKeepsMovingIsDocChanged` move the file between the stage and the commit.
- The edition tests cover these cases: writing a translation through its own file; materializing a missing one without creating its directory before the commit; rejecting an edit that would rewrite an existing Markdown translation (alone, and with an edit beside it `not_applied`); reporting the editions that a source edit leaves stale; and editing an archive member in place. `TestFileHome_MaterializeWritesAnEditionFileFromTheDocument` writes a block missing from an existing translation under `Options.Materialize`. It keeps the translation's other messages in the document's order and drops one that only the translation had. Without the option, the same change adds the key beside the one before it and keeps the rest. `TestFileHome_MaterializeBringsADriftedEditionFileBackToTheDocument` writes a translation whose blocks no longer pair with the document's, under a change that changes no content. It leaves a translation that still pairs unwritten. `TestFileHome_ABilingualTranslationFileHoldsTheEditionAsItsTranslation` reads a French PO catalog beside an English one as its msgstr. It keeps every translation the change leaves and the catalog's header, also under `Options.Materialize`, until the source gains a message.
- `TestFileHome_AnEditionFileThatMovesDuringTheStageIsReadAgain` lets another writer save the German file right after the stage read it. The edit is applied again to what that writer wrote, and an edit of the same block is rejected as `stale`.
- `TestFileHome_KeepsABackupOfWhatACommitReplaces` writes a backup with the original bytes and mode on a commit, and none for a preview, a rejection or an unchanged edit. `TestService_ReadEachReadsTheWholeDocument` reads past the page size in one pass.
- The structure tests add and remove keys of JSON, YAML and ARB catalogs with content edits beside them. They write a new block's edition into an existing translation and into a new one, remove a block from every translation, and apply a file's key prefix. They put a new key without an anchor into the mapping its key points to in every file, and make the edits again when the file moved. They reject a key without a block, an anchor without a partner in a translation, and a format that adds no blocks. The operations matrix (`core/formats/opsmatrix_structural_test.go`) checks each format that declares the operations against its cells.
- `TestFileHome_OneFileNamedTwiceIsRefused` puts two members of one archive, and a file and a link to it, in one change set. `TestFileHome_ACommitInterruptedAfterOneFileReportsWhatLanded` stops a rename after another one succeeded. `TestFileHome_ABilingualFileTakesOnlyTheEditionsItHolds` edits the translation in an XLIFF file and a PO catalog, and rejects the editions those files cannot store. `TestFileHome_KeepsItsLockDirectoryToItsUser` rejects a lock directory that others may write to. `TestFileHome_PreparesTheLockDirectoryAtTheFirstCommit` runs `PrepareLocks` once, at the first commit and never on a read.
- `TestProduce_CommitsWhatTheRunWrote` commits a produced document over the file it read, and creates a new file's directory only at the commit. It leaves a file that already contains the bytes. It keeps a file that a person saved or another writer created in the meantime, and reports it as moved. `TestProduce_TakesTheLockAChangeSetCommitsUnder` takes a change set's commit lock and checks that the produced document waits for it, and is then rejected because the change set landed first. `TestProduce_AHomeThatWritesNothingStagesNothing`, `TestProduce_AHomeThatWritesNothingStillWritesUnderItsTree` and `TestProduce_KeepsTheModeOfTheFileItReplaces` cover the rest.
- In `core/workhome`, `TestWorkspaceHome_Conformance` runs the conformance suite on the German edition of a JSON file for which no file exists. `TestWorkspaceHome_KeepsTheEditionInTheLog` writes a kept edition that lands in no file. The edition is recorded once and reads back with the status and origin the write set. `TestWorkspaceHome_RefusesAStaleHead` rejects as `doc_changed` a commit staged on a head that another writer moved, and stores nothing.
- In the host, `TestChangeService_AProjectCatalogsTranslationLivesInItsTargetFile` reads and writes the French of a PO catalog and of a PO template in `po/fr.po`. It does this with and without a target language and through either file, and leaves the source's bytes unchanged. The host and Kapi Desktop conformance runs remove the French from `po/fr.po` beside `po/en.po`. The host's run also removes it from `locales/fr.json` beside `locales/en.json`. `TestChangeService_ASourceDocumentResolvesWithoutTheWholeRecipe` locates a source file and its translations without expanding a pattern. `TestChangeService_AReadWritesNothing` reads a project without creating its state directory. `TestMCPApplyEdits_EachProjectInItsOwnSourceLanguage` edits a translation in a project whose source language is the target language of another project.
