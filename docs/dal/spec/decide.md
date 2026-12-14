# Decision clients

## Client contract

`Client.Ask` MUST accept a JSON state and a map of named questions. It MUST return a `Result` that holds `Answers`, `Model` and `Fallback`. It MUST NOT change the state or the questions.

The state MUST be a JSON string, object, or array. Other JSON values MUST fail before a network request starts.

A question MUST have one of these types:

| Type | Criteria | Direct LLM value | Decisions answer field |
| --- | --- | --- | --- |
| `choice` | REQUIRED object of option keys and guidance | Selected option key string | `choice` |
| `noul` | OPTIONAL object with `true` and `false` guidance | Probability of yes as a number | `noul` |
| `score` | REQUIRED non-empty array of ordered guidance | Expected criteria index from 0 to `len(criteria)-1` | `score` |

An unsupported question type MUST fail. Missing required criteria MUST fail. Choice and noul criteria MUST be objects when present. Score criteria MUST be a non-empty array. Invalid criteria MUST fail before a network request starts.

`Answer.Noul` and `Answer.Score` MUST be nil when the answer does not have that value. `Answer.Probabilities` and `Answer.Confidence` MUST preserve the values returned by a Decisions model. An LLM adapter MUST NOT invent these values. It MUST return nil probabilities and zero confidence.

## Automatic reasoning effort

The agent MUST use the approval decider and its fallback chain for `auto`.
The effort judge MUST receive only a user prompt or a task assigned to a spawned child.
Mail and generated reminders MUST bypass the judge and reuse the thread's previous eligible automatic pick for this model in the current context.
Without such a pick, these turns MUST use the model default among eligible levels.
One four-second deadline MUST cover client selection, the primary request and all fallback attempts.
Thread shutdown MUST NOT wait for an effort judge that ignores cancellation.
Each open thread MUST allow at most one outstanding effort judge call.
The agent MUST ask one `choice` question named `effort`.
The state MUST contain only `task` and `model`, masked under [secret masking](secrets.md).
The agent MUST limit the user or delegated task text to 2000 UTF-8 bytes and the model identifier to 1024 bytes.
Options MUST be the model's declared levels among `low`, `medium`, `high` and `xhigh`.
The agent MUST NOT select `max`.
A single eligible level MUST bypass the judge.
Without an eligible level, the request MUST omit reasoning effort.
On failure or an invalid answer, the agent MUST reuse the previous eligible pick for this model in the current context.
Without a previous pick, it MUST use `medium` when available, otherwise the first eligible level.

## Adapter specifications

`Parse` MUST accept `decisions:<vendor>/<model>`, `llm:<role>` and `llm:<provider>/<model>`.
It MUST return the adapter and the complete identifier.
It MUST reject unknown adapters, unknown decision vendors and empty identifiers.
The first slash separates the sign-in provider from the model.
Further slashes MUST remain part of the model.
OpenRouter Jev MUST use `decisions:openrouter/typesafe/jev-1.14`.
A `typesafe` prefix MUST route directly to TypeSafe.
When the selected vendor lacks credentials, sign-in guidance MUST also name any signed-in vendor's selection that routes the same model.
For either TypeSafe input `jev-latest` or `jev-1.14`, guidance MUST suggest OpenRouter's `typesafe/jev-1.14` when signed in there.
For OpenRouter Jev, guidance MUST suggest only `decisions:typesafe/jev-latest` when signed in to TypeSafe.
Failed checks and approval requests MUST identify the failure and give a recovery step.
Sign-in failures MUST include `/login <provider>` when the provider is known.
Checks and approval declines MUST distinguish missing credentials from rejected credentials.
A sign-in decline MUST give one login instruction in one sentence without the underlying error chain.
After successful sign-in from Decider, clients MUST tell users how to reopen Decider and choose that vendor.
Key prompts MUST give the vendor's documented key format or tell users where to create a key.

## Decisions adapter

Every vendor MUST use JSON over HTTP POST.
The adapter MUST send `Content-Type: application/json` and `Accept: application/json`.
It MUST obtain the selected provider's key under the request context before sending any data.
All vendors except Gemini MUST use `Authorization: Bearer <token>`.
Gemini MUST use `x-goog-api-key` instead.
OpenAI MUST use the OpenAI API key and MUST NOT use ChatGPT sign-in.

| Vendor | Default model | Codec | Endpoint | Batch size |
| --- | --- | --- | --- | --- |
| `typesafe` | `jev-latest` | System One | `https://api.typesafe.ai/v1/systemone` | 32 |
| `openrouter` | `typesafe/jev-1.14` | System One | `https://openrouter.ai/api/alpha/decisions` | 32 |
| `subq` | `subq-snap-1.3` | System One | `https://api.subq.ai/v1/systemone` | 256 |
| `liquid` | `d1.3` | System One | `https://api.liquid.ai/decisions/v1/systemone` | 128 |
| `baseten` | `decision-models/baseten-bison-latest` | System One | `https://inference.baseten.co/v1/systemone` | 256 |
| `nace` | `drex-latest` | System One | `https://console.nace.ai/v1/systemone` | 512 |
| `perplexity` | `pplx-decider-latest` | System One | `https://api.perplexity.ai/v1/decisions` | 32 |
| `google` | `gemini-decision-1` | Gemini | `https://generativelanguage.googleapis.com/v1beta/decisions` | 1000 |
| `inception` | `mercury-decide` | System One | `https://api.inceptionlabs.ai/v1/decisions` | 32 |
| `cloudflare-workers-ai` | `@cf/cloudflare/clef` | System One | `https://api.cloudflare.com/client/v4/accounts/{account}/ai/run/{model}` | 64 |
| `openai` | `gpt-6-luna` | OpenAI | `https://api.openai.com/v1/decisions` | 400 |

Perplexity and Inception use a local batch size of 32, not a vendor limit.
Baseten MUST also limit batches to 512 options, counting each noul as two.
The adapter MUST split oversized requests in question name order and merge answers by name.
All batches MUST share one deadline.
A failed batch MUST discard all partial answers.

System One MUST send `model`, `state` and named `questions` and read named `answers`.
Workers AI MUST put the complete model path in the URL and its final segment in `model`.
It MUST read `result.answers` and MUST NOT expose the account ID or token in errors.
Gemini MUST send `input` instead of `state` and map noul guidance to `true_description` and `false_description`.
OpenAI MUST send `input` and an array of named `predicate`, `choice` or `score` questions.
It MUST map choices to `choices` and ordered scores to `levels`.
It MUST read named answers from the response array and map predicate `probability` to `noul`.
Both input codecs MUST send structured state as JSON text.

The decoder MUST stream the response and ignore unknown fields.
It MUST reject malformed JSON, missing answers, mismatched types and invalid scores with `ErrAnswer`.
The decoder MUST reject successful HTTP bodies larger than 1 MiB with `ErrAnswer`, even when the first MiB contains a valid answer.
An answer with type `refusal` MUST return both `ErrRefusal` and `ErrAnswer`.
It MUST NOT count as approval.
A non-2xx response MUST preserve its HTTP status and limit the error body to 1 MiB.
HTTP 401 and 403 MUST report `ErrSignIn`.
HTTP 429 MUST preserve `Retry-After` for cooldown.

## LLM adapter

Provider errors with HTTP 401 or 403 MUST report rejected credentials and keep provider details in the masked product log.

The LLM adapter MUST use the supplied `model.Provider` and model identifier. It MUST place the state and questions in one user message. It MUST set a system prompt that requires only one JSON object and no other text. The prompt MUST define the score scale as the expected zero-based index into the criteria.

The response object MUST map each question name to its direct value. It MUST contain every requested name and no other name. Duplicate names MUST fail. Choice values MUST be strings. Noul and score values MUST be numbers. A score outside `0` through `len(criteria)-1` MUST fail. The adapter MUST NOT accept Markdown fences, prose, explanations, tool calls, and separate answer objects.

The adapter does not check that a noul value lies in 0 through 1.

The adapter MUST concatenate text deltas in stream order. A provider stream failure MUST fail the request. Invalid JSON or an invalid answer shape MUST return an error containing `llm: invalid JSON`.

## Time limits

Every `Ask` call MUST use a child context with an 8-second default timeout. `DecisionsConfig.Timeout` and `NewLLMWithTimeout` MAY set a shorter timeout for tests or deployments. A non-positive configured timeout MUST select the default.

A shorter caller deadline MUST take precedence. Cancellation and deadline errors MUST remain available through `errors.Is`.

## Fallback

The approval decider and judge factories MUST read the live `approval_decider.decider` and `roles.smol` settings for each new decision.
An explicit per-call judge selection takes precedence.
Clearing the decider setting restores automatic selection.
Automatic selection MUST prefer `decisions:typesafe/jev-latest` with a TypeSafe credential.
Otherwise it MUST choose `decisions:openrouter/typesafe/jev-1.14` with an OpenRouter credential or `llm:smol` without one.
Other native vendors MUST require explicit selection.

`WithFallback` MUST use one ordered sequence:

1. Try the selected primary.
2. Try `roles.smol` when configured, otherwise the active preset's `smol` model.
3. Try the active preset's `smol` fallbacks in order.

Without an active preset, step 3 MUST use each signed-in chat provider's built-in smol model in provider priority order.
Providers without a built-in smol model MUST contribute nothing to that step.
Every built-in preset MUST use each provider's smol model for both the smol role and its fallbacks.
User presets MUST supply their own smol model and fallback order.
The smol phase MUST skip providers without usable credentials.
It MUST NOT list catalogs, match model names or substitute the thread model.
Selecting `llm:smol` MUST start directly at step 2.

Each known adapter and resolved provider/model identity MUST be tried at most once, ignoring case.
Different adapters remain distinct.
With no other candidate, `WithFallback` returns the primary client unchanged.

Each call returns `context.Cause(ctx)` first when the parent context is already done. It checks parent cancellation before each attempt and before accepting a result.

The primary attempt runs under a fresh 8-second deadline. Lazy client construction and `Ask` both run inside that attempt. The attempt context is canceled when the attempt finishes.

An expired attempt is normalized to its context cause. A typed HTTP error keeps its status and its retry hint through that normalization.

A successful primary result returns its answering model and an empty `Fallback` string. A parent cancellation or deadline returns the parent cause without fallback.

Sign-in failures (`ErrSignIn`, HTTP 401 or HTTP 403) MUST NOT start a cooldown.
The next decision MUST try the primary with the current credentials.
Other primary availability, provider resolution, HTTP, transport or timeout failures record a cooldown of `max(60 s, Retry-After)`.
`ErrAnswer` and `ErrRequest` record no cooldown. Parent cancellation records no cooldown.

The cooldown map is host owned, mutex protected and memory only. It is keyed by the primary model identity. An update keeps the later expiry. Expired entries are removed on lookup and insertion.

A cooldown hit supplies a `*CooldownError` as the primary cause and skips the primary request. The skip does not extend the expiry.

The smol phase gets a separate fresh 8-second deadline, bounded by the caller context.
All smol attempts MUST share that deadline.
A candidate already cooling down as a primary MUST be skipped without extending its cooldown.
The fallback chain MUST disable provider retries so each candidate gets one attempt.
A rate-limited smol candidate MUST record its own cooldown by the primary cooldown rule.

The first valid answer ends selection, even when its score declines approval.
A successful fallback reports the answering model and stores `<primary model>: <primary error>` in `Result.Fallback`.
If no model answers, the approval decider MUST decline.
Fallback MUST NOT change the threshold or bypass an approval check.

A single failure returns its original cause.
Multiple failures return a `*FallbackError` whose `Unwrap` preserves every typed cause, including cancellation during fallback.

`Result.Model` names the answering model, never the requested role. An empty answering model or a missing answer fails as an answer category error.

A refusal, tool-call answer, malformed JSON, missing answer, type mismatch or invalid score reports `ErrAnswer`. A request encoding failure or an invalid question definition reports `ErrRequest`. Both categories trigger fallback.

`decide.HTTPError` and the provider `model.HTTPError` carry the status and the parsed `Retry-After`. Callers read them with `errors.As`. No caller parses error text to recover a status or classify a failure.
