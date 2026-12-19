<p align="center"><img src="brand/logo.png" width="112" alt="nelsul accounts logo: a person inside a ring in the colors of the apps"></p>

# accounts

One account for every app under nelsul.com: [Cotinha](https://cotinha.nelsul.com), [Games Night](https://gamesnight.nelsul.com), Albums, EasyLife and the next ones. One login, one profile (name, @, photo) and one list of friends, live at **https://accounts.nelsul.com**.

This service has no screens. Every app keeps its own login, profile and friends screens and calls this API; the apps keep their own data (rooms, debts, notifications) and point at people by account id.

## Public API (called from the apps' pages)

The browser calls `https://accounts.nelsul.com/api/...` with `credentials: 'include'`. Only the origins in `ALLOWED_ORIGINS` get CORS, and requests that change data from any other origin are refused: every `*.nelsul.com` page is the same "site" for cookies.

| | |
|---|---|
| `POST /api/auth/request-code` `{email, app}` | emails a 6-digit code; `app` (`cotinha`, `gamesnight`, `albums`, `easylife`) dresses the email as that app (see [Login emails](#login-emails)) |
| `POST /api/auth/verify` `{email, code}` | logs in: sets the `nelsul_session` cookie on `.nelsul.com`, so every app is logged in |
| `POST /api/auth/logout` | logs out of every app |
| `GET` / `PATCH /api/me` `{name, handle}` | the profile |
| `POST` / `DELETE /api/me/avatar` (multipart `file`) | a new photo, or no photo |
| `GET /api/handles/available?handle=` | whether a @ is free |
| `GET /api/users/search?q=`, `GET /api/users/by-handle/{handle}` | find people, with how they relate to you |
| `GET /api/friends`, `DELETE /api/friends/{id}` | friends |
| `GET` / `POST /api/friend-requests`, `POST /api/friend-requests/{id}/{accept,decline,block,cancel}` | friend requests |
| `DELETE /api/request-blocks/{id}` | lift a "not for a day" block |
| `GET /avatars/{id}` | anyone's photo (redirects to the picture in R2) |

Error messages are in Portuguese, ready to show.

### Native apps

The iOS and Android apps (Albums, EasyLife) call the same endpoints without a browser, so they send no `Origin` and no cookie:

1. `POST /api/auth/request-code` `{email, app: "albums"}`.
2. `POST /api/auth/verify` `{email, code}` answers with the profile **plus `session_token`**, and sets no cookie.
3. Every later call, here and to the app's own API, sends `Authorization: Bearer <session_token>`. `POST /api/auth/logout` with that header ends the session.

The app keeps the token in encrypted storage (Android Keystore), out of backups. Browsers always send an `Origin` on `POST`, `PATCH` and `DELETE`, so a web page is never treated as a native app and never gets the token in the body. A request with the session cookie and no `Origin` is still refused, as before. The bearer token can't be used for request forgery, because a browser never adds that header by itself.

## Login emails

The login code is the only email accounts sends. It comes dressed as the app that asked for it (its `app` in `request-code`): that app's logo, name and colors, with a footer saying the same nelsul account works in every app. An unknown or missing `app` gets the nelsul look. Each email is HTML with a plain-text copy; the code is also in the subject, so phones can offer it.

<table>
  <tr>
    <td align="center"><img src="docs/emails/cotinha.png" width="260" alt="Login code email dressed as Cotinha: dark green with a lime code box"><br>Cotinha</td>
    <td align="center"><img src="docs/emails/gamesnight.png" width="260" alt="Login code email dressed as Games Night: dark with a red code box"><br>Games Night</td>
    <td align="center"><img src="docs/emails/albums.png" width="260" alt="Login code email dressed as Albums: night purple with a butter-yellow code box"><br>Albums</td>
  </tr>
  <tr>
    <td align="center"><img src="docs/emails/easylife.png" width="260" alt="Login code email dressed as EasyLife: light mint with a blue code box"><br>EasyLife</td>
    <td align="center"><img src="docs/emails/accounts.png" width="260" alt="Login code email with the nelsul look, for an unknown app"><br>Any other app (nelsul)</td>
    <td></td>
  </tr>
</table>

- The brands (name, colors, logo) are in [`api/mail_brand.go`](api/mail_brand.go); the logos are embedded from `api/mailassets/` and served at `/mail/{app}.png`, so the emails load them from `PUBLIC_URL`.
- A new app: add it to `brands`, drop a 128×128 PNG in `api/mailassets/`, and send its id as `app`.
- To look at every email: `cd api && go run . mail-preview /tmp/mails` writes one HTML file per app (with the logos) to open in a browser. The pictures above are those files in headless Chrome at 2×.
- The accounts logo is [`brand/logo.svg`](brand/logo.svg): one person inside a ring in the apps' colors.

## Internal API (called by the apps' servers)

It listens on its own port (8081), reachable only on the `nelsul` Docker network as `http://accounts:8081`, and every call carries `Authorization: Bearer <INTERNAL_TOKEN>`.

| | |
|---|---|
| `GET /internal/session` with `X-Session-Token: <cookie value>` | the account behind a session, or 401 |
| `GET /internal/accounts/{id}` | one account |
| `GET /internal/accounts/{id}/friends` | someone's friends, as whole accounts (with email and `updated_at`) |
| `GET /internal/friends?a=&b=` | `{"friends": bool}` |

## Hooks (served by the apps)

Apps listed in `APP_HOOKS` answer two calls, with the same token:

- `POST /internal/accounts/events` `{type, from, to, at}`: `friend_request` and `friend_accepted`, so an app can notify people its own way. Best effort.
- `GET /internal/accounts/can-unfriend?a=&b=` → `{"ok": bool, "reason": "..."}`: an app can keep two people friends while something is open between them (Cotinha: a debt). If an app can't answer, the friendship stays.

## How an app moves to accounts

1. Its login screen calls `request-code` and `verify` here instead of its own API; its profile and friends screens call this API too.
2. Its server reads the `nelsul_session` cookie and asks `GET /internal/session` (cached for a minute).
3. It keeps a local `users` row per account (`account_id` column) for its own tables, created the first time the person shows up and matched by email for people who were there before.
4. It refuses requests that change data when their `Origin` is not the app itself.

## Merging the apps' people (once)

`accounts merge` builds the accounts from the users and friendships of Games Night and Cotinha (read-only) and copies their photos:

- the same email is one person, one account;
- Games Night's name, @ and photo come first, Cotinha only fills what is missing;
- friends in either app are friends; pending requests stay pending, and two people who asked each other become friends; running blocks stay;
- accounts and links that already exist are left alone, so running it again is safe.

Without `MERGE_APPLY=true` it only prints the plan. Settings: `GAMESNIGHT_DATABASE_URL`, `COTINHA_DATABASE_URL`, `GAMESNIGHT_S3_BUCKET`, `COTINHA_S3_BUCKET`, and optional `<APP>_S3_ENDPOINT` / `_ACCESS_KEY` / `_SECRET_KEY` when a bucket needs other keys. See `api/merge.go` and `api/merge_friends.go`.

## Stack

Go (chi, pgx, embedded SQL migrations), Postgres 17, photos in Cloudflare R2. Same shape as Cotinha and Games Night.

## Local development

Every app develops against one local account service, started from [`dev/accounts.dev.yml`](dev/accounts.dev.yml). Each app keeps a copy of that file (keep them the same), so contributors of an app never need to clone this repo. The project name is fixed (`nelsul-accounts`), so Cotinha and Games Night running together share the same containers.

```bash
docker compose -f accounts.dev.yml up -d --build     # in an app: accounts on :8092, internal API on :8093
docker compose -f accounts.dev.yml logs -f accounts  # login codes are printed here (no email is sent)
```

- **Test people**, the same in every app: Ana, Bruno, Carla, Davi, Elisa, Fábio, Gabi, Hugo, Íris, João, Kika and Lia, as `<handle>@example.test`. Ana, Bruno, Carla and Davi are friends with each other; Elisa has asked Ana. Each has a fixed session: send the cookie `nelsul_session=tok-<handle>` (for example `curl -b nelsul_session=tok-ana http://localhost:8092/api/me`).
- **One login for every local app:** cookies on localhost ignore the port, so logging in on Cotinha (5173) logs you in on Games Night (5175), as in production.
- **The internal API** uses the token `dev-internal-token`.
- **Updating:** the stack builds `main` from GitHub; `up -d --build` picks up new versions.

To work on accounts itself, stop the container and run it from source on the same ports, database and bucket:

```bash
docker compose -f dev/accounts.dev.yml up -d db s3   # or: docker compose -f dev/accounts.dev.yml stop accounts
./dev.sh                                              # API :8092, internal API :8093; login codes print here
```

`DEV_SEED=true` (test people) refuses to run with secure or parent-domain cookies, so it can't run in production. `AVATAR_PROXY=true` serves photos through the API when the bucket can't be reached from the browser, as in the container stack.

## Deploy

Every merge into `main` runs CI and deploys to the VPS (`~/apps/accounts`, public API on `127.0.0.1:3400` behind nginx, Postgres on `127.0.0.1:5436`). The container joins the external `nelsul` Docker network as `accounts`.
