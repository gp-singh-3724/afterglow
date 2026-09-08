# Bmiss outreach

**Send to:** `contact@bmiss.com` (named in their privacy policy; domain has live
MX records, no website).
**Company:** Beishijie Technology Limited / 貝視界科技有限公司 — 15/F, Unit 08,
China Taifook Commercial Building, 1A-1L Tung Choi Street, Kowloon, Hong Kong.

**Before sending, read this:** do not send until the POC exists and you can
attach or link a real rendered recap. A working artifact built from their own
platform's comments is a completely different conversation from a description
of one. Everything below assumes you have it.

**On language:** the company is Hong Kong based. Keep the English short and
plain — short sentences, no idiom, no marketing voice. Consider sending
Traditional Chinese alongside it if you can get a good translation; don't send
machine-translated Chinese, it reads worse than plain English.

---

## The frame

Do not open by asking for API access. Open with a thing you made for one of
their streamers, and let the ask follow.

The interest you share with them is concrete: **a 17k-download platform lives
or dies on whether its streamers keep streaming.** Creator churn is existential
at their size, and the biggest driver of churn is people getting discouraged
and quitting. A feature that makes streamers feel their audience's warmth is
directly aligned with their retention problem — it is not a favour they'd be
doing you.

Ask for the smallest possible thing. One streamer, her consent, read-only.
Not a public API, not a partnership, not a contract.

---

## First email — short on purpose

> **Subject:** A gift I built for one of your streamers
>
> Hello,
>
> I built something small for a streamer on Bmiss. After a stream ends, it
> collects the kind things her viewers said and turns them into a page she can
> keep. Nothing is generated — every message is real and from a real viewer.
>
> Here is the one I made for her: [link]
>
> I built it because streamers remember the one harsh comment and forget the
> forty kind ones. The kind ones scroll past in seconds. This gives them
> somewhere to land.
>
> I have no API access, so I put this together by hand. Two questions:
>
> 1. Is there any way for a streamer to get a copy of her own comment history?
>    Your privacy policy mentions data portability, so I assume some process
>    exists.
> 2. Would you be interested in this as a feature on Bmiss? I am happy to hand
>    over what I have built, or to help build it with you. I am not looking to
>    charge you for it.
>
> Thanks for your time,
> [name]

**Why this shape:** the artifact does the persuading. The ask is two clear
questions, one small and one large, so an easy "yes" to (1) is available even
if (2) is ignored. Explicitly not charging removes the reason to route it to
someone who will never reply.

---

## If they reply — the one-pager

### What it is

After a stream ends, the streamer receives a page of the genuinely warm things
her viewers said — the message of the night, five to eight more, who came back
after being away, who spoke for the first time, who has been there for every
stream. Every word is real, attributed, and unedited.

### What it is not

- It does not post anything into chat. Read-only, always.
- It does not generate, reword, or invent comments. A model selects and orders
  real messages; it never writes them.
- It does not show the streamer the negative comments — not even a count.
- It does not display anything during the stream.

### Why it matters to Bmiss

Streamers quit because they get discouraged, and they get discouraged because
of an asymmetry in how chat works, not because their audience dislikes them.
Hate arrives as a spike — several messages in seconds, impossible to ignore.
Warmth arrives as a drizzle, one message at a time, visible for four seconds
before it scrolls away. The same audience produces both, and only one of them
is remembered at 2am.

Every streamer who quits is a streamer Bmiss stops earning from. This addresses
the reason they quit, using data the platform already has.

### What we would need

Read-only access to comments for streamers who opt in. That is the whole
technical ask. Either:

- a data export the streamer can request for herself, or
- a read-only API scoped to a consenting streamer's own streams, or
- you build it internally and we hand over everything we have

Any of the three works. The third is genuinely fine.

### On privacy

Viewers' words get republished on a page, so: attribution is preserved exactly,
recaps are unlisted by default, any viewer can have their messages excluded
permanently, and raw comment data is deleted on a short retention window. If
Bmiss builds this internally these become platform policy decisions, which is
frankly the better outcome.

---

## Realistic expectations

Most likely outcome is no reply. Second most likely is a support-desk response
that doesn't understand the question. Send it, then get on with the plan in
TASKS.md — this route is worth one email and zero blocked work.

If they do engage, the prize is large: sanctioned read access removes the
entire capture problem, the fragility, and the ToS grey area in one step.
