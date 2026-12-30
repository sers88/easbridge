# Threading by the Exchange conversation

Exchange keeps a conversation in the `Thread-Index` header; many replies it hands out have no usable `In-Reply-To` or
`References` (their parent is not in the mailbox, or Outlook did not write them). IMAP clients then show each reply
alone.

With `EASBRIDGE_THREAD_INDEX=on` the bridge reads the first 22 bytes of `Thread-Index` (the conversation's root block),
makes a stand-in Message-ID from them, `<conv-…@thread.easbridge.invalid>`, and puts it first in `References`. The
headers it had keep their place after it. Clients that join messages by the first `References` entry (plMail and most
JWZ-style threaders) put the whole conversation together.

What is left alone:

- messages without a `Thread-Index`, or with one that is not a valid header block;
- messages signed with DKIM (a changed header breaks the signature);
- messages where the root already comes first.

The rewrite happens when a message is stored, so it costs nothing later. Turning it off stops it for new mail; the
mail already rewritten keeps the extra entry.

## Existing mail

New mail only is rewritten. For the mail already stored set `EASBRIDGE_THREAD_INDEX_REBUILD` to any mark, for example
a date, and restart. At start, before anything connects to Exchange or listens, the bridge rewrites every message once,
gives each changed folder a new UIDVALIDITY (IMAP forbids new bytes under an old UID) and records the mark. A start with
the same mark does nothing; a new mark runs it again, and messages already rewritten are skipped.

Clients drop their copy of the changed folders and download them again, which for a large mailbox takes a while: plan
it outside working hours. One transaction per folder: a rebuild cut short leaves whole folders done, and the next
start finishes the rest. The log has the counts of messages and folders and the time it took.