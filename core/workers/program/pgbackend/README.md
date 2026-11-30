# pgbackend — a filesystem program.Store

`pgbackend` is one implementation of `program.Store`: Programs live on disk as a
directory each, and this package adapts `kit/wsbackend.EmbeddedBackend` into the
store contract. It carries no bus identity — it is the *storage half* injected
into the program worker's `program.ProgramBackend`, the sibling of
`quickjsexec`'s execution half. Callers hand over and receive content, never a
directory path or a serialisation.

## Layout on disk

A Program is a self-contained directory whose entry file is `PROGRAM.md`, or
`SKILL.md` so a mainstream agent's skill folder drops in unchanged. The entry
holds YAML frontmatter (a `program.Meta`) followed by the content body; every
other file in the directory is one of the Program's sub-contents. Discovery
walks the mount recursively, so a Program may sit at any depth, and it stops at
each Program boundary — a nested Program is not another's content.

The name → directory mapping is private. `List` and lookup expose only the
abstract address `{name}` (or `{name}/rest`); a name with no entry on disk is
taken to be a Program about to be created, which is what `Upsert` needs. Names
must be unique: on a collision the first directory in walk order wins and the
duplicate is logged.

## The Store methods

| Method | At `{name}` (root) | At `{name}/rest` (deeper) |
|---|---|---|
| `List` | every Program on disk | — |
| `Read` | the entry body, frontmatter stripped | that file's text |
| `Upsert` | write/replace frontmatter; **body preserved** | — |
| `Write` | replace the body; **frontmatter kept** | write that file |
| `Edit` | find-and-replace in the entry file | find-and-replace in that file |
| `Remove` | delete the Program's directory | delete that file |

`Upsert` and `Write` split the two halves deliberately: a new Program starts
with an empty body, an update never silently drops text the author wrote.
Frontmatter is `---`-delimited YAML (`parseFrontmatter`/`renderEntry`); a file
with no frontmatter is body-only, and `readMeta` defaults the name to the
directory's base and the content type to `playbook`. `FormType` comes from the
extension — `.niq` is `script`, everything else (including the markdown entries)
is `prompt` (`formTypeFromPath`).

A `name → directory` index keeps single-address operations off the walk:
`List` refreshes it, a lookup miss triggers exactly one refresh (so a Program
added straight to disk is found), and `Upsert`/`Write`/`Remove` invalidate it.

## Boundaries and place in the ladder

Under `workers/program`, but not a worker: no `baseworker`, no channel, no
events. It imports only `itfs/program` and `kit/wsbackend` and implements the
`program.Store` interface (`var _ program.Store = (*Backend)(nil)`). Where the
bytes go is this package's private business; the program worker only sees
Programs.

```go
b := pgbackend.New("/path/to/programs")   // one mount
var _ program.Store = b
progs, err := b.List(ctx)
```

It deliberately does **not** execute anything (that is `quickjsexec`) and does
not decide a Program's meaning — it only stores the frontmatter and body as
given.
