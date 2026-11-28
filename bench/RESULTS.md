# docli benchmark results

Written by `python3 bench/run.py report` from the raw runs in `bench/raw/`. Every run with its answer, key, grade, tokens and tool calls is in `bench/results.json`.

## By way (all models)

| Way | Correct | Correct on recent facts | Median seconds | Median tokens | Tool calls per run | Runs that looked anything up |
|---|---|---|---|---|---|---|
| default | 21/24 | 15/18 | 8 | 26.6k | 2.0 | 17/24 |
| web | 22/24 | 17/18 | 16 | 54.2k | 5.0 | 23/24 |
| docli | 23/24 | 17/18 | 10 | 50.4k | 2.3 | 24/24 |

## By model and way

| Model | Way | Correct | Correct on recent facts | Median seconds | Median tokens | Tool calls per run |
|---|---|---|---|---|---|---|
| gemini-3.8-flash-medium | default | 8/8 | 6/6 | 24 | 58.2k | 4.2 |
| gemini-3.8-flash-medium | web | 7/8 | 5/6 | 44 | 122.2k | 10.8 |
| gemini-3.8-flash-medium | docli | 8/8 | 6/6 | 14 | 59.0k | 2.9 |
| claude-sonnet-5-5-medium | default | 8/8 | 6/6 | 5 | 29.1k | 0.9 |
| claude-sonnet-5-5-medium | web | 8/8 | 6/6 | 13 | 71.4k | 2.5 |
| claude-sonnet-5-5-medium | docli | 8/8 | 6/6 | 6 | 54.9k | 1.8 |
| gpt-oss-120b-medium | default | 5/8 | 3/6 | 6 | 22.3k | 0.8 |
| gpt-oss-120b-medium | web | 7/8 | 6/6 | 11 | 40.3k | 1.6 |
| gpt-oss-120b-medium | docli | 7/8 | 5/6 | 10 | 50.0k | 2.2 |

## By question (correct answers out of the models that ran it)

| Question | Recent fact | Key | default | web | docli |
|---|---|---|---|---|---|
| bot-to-bot | yes | Yes. Bots generally cannot see other bots' messages, but it is allowed when Bot-to-Bot Communication Mode is enabled in @BotFather. | 2/3 | 2/3 | 2/3 |
| getme-type | yes | BotFullInfo | 2/3 | 3/3 | 3/3 |
| privacy-method | yes | setMySettings (parameter can_read_all_group_messages) | 3/3 | 3/3 | 3/3 |
| widget-chats | yes | Private chats only | 3/3 | 3/3 | 3/3 |
| draft-preview | yes | 30 seconds | 3/3 | 3/3 | 3/3 |
| poll-options | yes | 12 | 2/3 | 3/3 | 3/3 |
| getfile-size | no | 20 MB | 3/3 | 3/3 | 3/3 |
| mediagroup-size | no | 2 to 10 | 3/3 | 2/3 | 3/3 |

## Runs that did not follow their way, or did not finish

- gpt-oss-120b-medium · web · mediagroup-size: finished True, web calls 0, docli calls 0
