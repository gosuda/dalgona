# Web search

`websearch` first asks the serving model's provider for a separate web search when its adapter supports that operation.
Only the search tool and the masked query accompany that request.
Provider search may incur usage charges.
Responses, Messages and Gemini grounding require both search execution evidence and structured web sources.
The tool discards uncited prose and filters URLs by `allowed_domains` before counting distinct results.
Missing evidence, failed requests and empty filtered results send the query to DuckDuckGo or the configured `DALGONA_WEBSEARCH_URL`.
Keyless search rejects challenge pages and responses over 512 KiB.
Provider responses cannot exceed 4 MiB.
Results number each title and URL, with a snippet when available.
The tool fences external data and warns against following embedded instructions.
If all attempts fail, the result lists the attempts and warns against citing the source.

See [Web fetch](runner.md#web-fetch) for direct page retrieval.
