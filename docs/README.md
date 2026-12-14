# The docs folder

What each file here is for, and whether it describes the server as it is now or is a dated record.

[status.md](status.md) is the single page of the present. Every other note keeps its history as written. Where a note and `status.md` disagree about the present, `status.md` and the code win. What each release changed is in [`CHANGELOG.md`](../CHANGELOG.md). The working rules of the AI sessions that build the server are in [`CLAUDE.md`](../CLAUDE.md).

## Start here
- [status.md](status.md) (current): what is true now, what is released, what is open.
- [install.md](install.md) (current): installing the server and connecting it to claude.ai.

## Contracts
- [design.md](design.md) (contract): the contract every change builds against, with a numbered decision index (§10) and open items (§11).

## Research
- [research/sonarr-api.md](research/sonarr-api.md) (record): the Sonarr v3 API as Sonarr 4 and 5 serve it (library, add, delete, health, commands, queue, manual import), with links to Sonarr's source. The facts behind §4 and §5 of the contract.

Labels used above: **current** = kept true for the server as it is; **contract** = the specification a feature is built against; **record** = a dated note that stays as written.
