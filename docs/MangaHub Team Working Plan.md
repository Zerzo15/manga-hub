MangaHub Team Working Plan

1\. The system include:

•        Go/Gin REST backend

•        Go tview terminal user interface

•        Backend SQLite database

•        Separate catalog SQLite database

•        Separate gRPC Catalog Service

•        TCP progress synchronization

•        UDP new-chapter notifications

•        WebSocket discussion rooms

•        JWT authentication

•        Automated and manual verification

•        README.md and REPORT.pdf 

2\. Required running programs

The project will run as three separate Go programs:

 

cmd/catalog  → gRPC Catalog Service and catalog.db  
cmd/backend  → Gin REST, TCP, UDP, WebSocket, and backend.db  
cmd/tui  	→ tview terminal client

 

Local ports:

 

| Component | Port | Purpose |
| :---- | ----: | :---- |
| Gin HTTP and WebSocket | 8080 | REST API and /ws upgrade |
| TCP | 9090 | Reading-progress synchronization |
| UDP | 9091 | New-chapter notifications |
| gRPC Catalog Service | 9092 | Backend-to-catalog communication |
| Redis, if implemented | 6379 | Optional manga-details cache |

All addresses should be configurable rather than repeated throughout the source code.

3\. Work load 

**Backend, authentication, library, TCP, and integration \- QUANG**

The backend/integration owner will be responsible for:

 

•        Maintaining the Go module and backend startup.

•        Completing the existing register and login implementation.

•        Validating requests and issuing/verifying JWTs.

•        Maintaining backend.db.

•        Completing the personal library API:

◦        GET /api/library

◦        POST /api/library

◦        PUT /api/library/:mangaId/progress

◦        DELETE /api/library/:mangaId

•        Ensuring SQL queries use the authenticated JWT user ID.

•        Implementing /api/health.

•        Implementing TCP progress synchronization.

•        Connecting Gin catalog routes to the gRPC client.

•        Maintaining the main TUI navigation and overall integration.

•        Coordinating end-to-end tests, demo startup, and final packaging.

 

**Catalog database, gRPC, and WebSocket discussion \- NGUYÊN**

The catalog/networking owner will be responsible for the following complete features.

- **Catalog database and seed data**  
  •        Create and maintain catalog.db.  
  •        Create the manga table with the required fields:

  ◦        id  
  ◦        title  
  ◦        author  
  ◦        genres  
  ◦        status  
  ◦        total\_chapters  
  ◦        description

  •        Prepare at least 30 distinct manga records.  
  •        Include at least four genres.  
  •        Seed the database only when it is empty.  
  •        Handle missing manga IDs and invalid chapter updates.  
- **gRPC Catalog Service**  
  •        Create proto/catalog.proto.  
  •        Define at least these unary RPCs:

  ◦        SearchManga  
  ◦        GetManga  
  ◦        UpdateChapters

  •        Generate and commit the Go protobuf/gRPC stubs.  
  •        Implement cmd/catalog as a separate process on port 9092.  
  •        Implement gRPC error statuses for:

  ◦        Invalid input  
  ◦        Missing manga  
  ◦        Invalid chapter updates  
  ◦        Internal failures

  •        Provide a simple test or documented command showing that the service works independently.  
- **WebSocket discussion feature**  
  •        Implement authenticated WebSocket upgrade at:

 

GET /ws

 

•        Implement a Hub or equivalent safe design for:

◦        Registering clients

◦        Removing disconnected clients

◦        Broadcasting messages

◦        Maintaining room membership

•        Ensure messages in one room do not appear in another room.

•        Ensure a disconnected client does not crash or block the service.

•        Implement or support the TUI discussion flow:

◦        Select a room

◦        Join the room

◦        Send a message

◦        Receive messages

◦        Leave or disconnect cleanly

 

This is a highlighted integration area because the WebSocket feature must work across the backend and TUI. The backend protocol, message format, authentication behavior, and TUI behavior must be agreed before implementation begins.

**Shared integration feature: UDP notifications**

UDP will be integrated after the catalog and gRPC flow is available.

## UDP task breakdown and responsibilities:

The UDP release functionality is outlined as a shared module. To prevent overlapping work, explicit task ownership must be defined between team members:

**Backend and integration responsibility includes \- QUANG**

* •        Implementing POST /api/admin/manga/:id/release.  
* •        Executing the gRPC UpdateChapters request.  
* •        Verifying catalog database modification prior to sending UDP alerts.  
* •        Connecting the release endpoint to the backend server.  
* •        Executing full system verification.

**Catalog and networking responsibility includes \- NGUYÊN**

* •        Establishing the UDP datagram schema.  
* •        Handling registration and removal of client endpoints.  
* •        Maintaining active subscriber socket addresses.  
* •        Broadcasting notifications to listeners.  
* •        Managing dropped or unreachable socket connections gracefully.  
* •        Writing UDP network test suites.

### Joint integration tasks

Both team members must collaborate on:

* •        Registering UDP listeners from the TUI client.  
* •        Receiving socket datagrams inside the TUI app.  
* •        Rendering pop-up alerts on screen via UI events.  
* •        Testing message isolation across different client states.

The end-to-end execution path flows as follows:

 

Admin demo trigger → Gin REST → gRPC client → catalog.db → UDP datagram → TUI notification

 

4\. Required API and message contracts

HTTP routes

The following routes should be implemented and kept consistent:

 

| Method | Path | Responsibility |
| :---- | :---- | :---- |
| POST | /api/auth/register | Register a user |
| POST | /api/auth/login | Authenticate and return JWT |
| GET | /api/manga?q=... | Search catalog through gRPC |
| GET | /api/manga/:id | Get manga details through gRPC |
| GET | /api/library | List the authenticated user’s library |
| POST | /api/library | Add a manga to the library |
| PUT | /api/library/:id/progress | Update progress and publish TCP event |
| DELETE | /api/library/:id | Remove a manga from the library |
| POST | /api/admin/manga/:id/release | Demo release, gRPC update, UDP alert |
| GET | /api/health | Backend health check |
| GET | /ws | Authenticated WebSocket upgrade |

The search route should use the query format shown above. If a separate /api/manga/search route is added, it must not conflict with /api/manga/:id.

 

TCP message format

TCP messages are newline-delimited JSON. The first message authenticates the connection.

 

Example progress event:

 

{"type":"progress\_updated","manga\_id":12 chapter":25,"version":2}

 

The event must be sent only to other active sessions belonging to the same authenticated user.

 

UDP message format

UDP uses one JSON object per datagram.

 

Example notification:

 

{"type":"new\_chapter","manga\_id":"12","chapter":26}

 

WebSocket message format

WebSocket chat messages must include the room.

 

Example:

 

{"type":"chat","room":"general","text":"Chapter 26 is out\!"}

 

The server must enforce room membership. A client must not be able to receive a room’s messages merely by placing another room name in its outgoing JSON.

 

5\. Working process

Step 1 — Agree on interfaces before coding

Before implementing each cross-component feature, confirm:

 

•        Route or port

•        Request and response JSON

•        Authentication behavior

•        Error behavior

•        Data ownership

•        Test scenario

•        Which files/packages will be changed

 

For gRPC, the .proto file is the contract. For WebSocket, the authentication and chat message contract must be agreed before the Hub and TUI client are finalized.

 

Step 2 — Work in separate branches

Each person works on a separate branch:

Do not commit directly to main.

Create a different branch for each major development process

Step 3 — Keep pull requests focused

Each pull request should cover one logical feature or a small related group of changes. A pull request should include:

 

1       Summary of the implementation.

2       Files or packages changed.

3       How to run it.

4       Tests performed.

5       Known limitations.

6       Any integration work still required from the other branch.

 

Example PR summary:

 

This PR adds the Catalog Service and catalog SQLite database.  
   
Request flow:  
Gin REST handler → gRPC client → cmd/catalog → catalog.db  
   
Tested:  
\- Search returns seeded manga.  
\- Unknown ID returns NotFound.  
\- Catalog starts as an independent process.  
\- Invalid chapter update returns an error.  
   
Integration still needed:  
\- Backend REST gateway routes.  
\- TUI catalog screen.

 

Step 4 — Review before merging

The reviewer should check:

•        The project builds.

•        Tests pass.

•        The change follows the agreed contract.

•        Authentication and user isolation are correct.

•        Errors are handled without hanging or crashing.

•        The code does not access the wrong database.

•        The feature can be demonstrated from the TUI when applicable.

 

The reviewer should leave comments for unclear code instead of approving without reading it.

Step 5 — Explain the change before merging

For protocol or integration work, the author gives a short walkthrough covering:

 

•        Entry point of the request.

•        Main data flow.

•        Concurrency or connection handling.

•        Failure behavior.

•        Test evidence.

 

The reviewer should be able to summarize the feature after the walkthrough. This helps both students understand the final code instead of treating review as only a merge permission.

 

Step 6 — Merge in dependency order

Use this general order:

 

7       Project structure and configuration.

8       Database schemas and seed data.

9       Protobuf contract and generated stubs.

10    Catalog gRPC server.

11    Backend REST and library completion.

12    TCP progress synchronization.

13    Gin-to-gRPC catalog gateway.

14    UDP release notifications.

15    WebSocket Hub and chat.

16    TUI integration.

17    End-to-end tests and report evidence.

 

After every important merge, run:

 

go fmt ./...  
go test ./...  
go build ./cmd/catalog ./cmd/backend ./cmd/tui

 

When supported by the environment, also run:

 

go test \-race ./...

 

6\. Milestones and working checkpoints

Milestone 1 — Project baseline

Expected results:

 

•        Three command entrypoints build.

•        Existing auth and basic library routes are available.

•        Backend database schema is documented.

•        Catalog database schema and seed plan are agreed.

•        .env.example or equivalent configuration file exists.

 

Milestone 2 — Catalog and gRPC checkpoint

Expected results:

 

•        At least 30 manga records are available.

•        At least four genres are represented.

•        catalog.proto is committed.

•        Generated stubs are committed or reproducibly generated.

•        cmd/catalog starts independently.

•        Search and details RPCs work.

•        Missing manga returns a controlled error.

 

Important checkpoint: Do not begin depending on the catalog service in the TUI until the independent catalog process, seed data, and basic RPC tests work. This feature is a major dependency for search, details, and chapter-release behavior.

 

Milestone 3 — Library and TCP checkpoint

Expected results:

 

•        Library listing, adding, updating, and removing work.

•        Progress range validation works.

•        Progress version increments.

•        Two sessions under one account receive progress updates through TCP.

•        A different user does not receive the event.

 

Milestone 4 — WebSocket checkpoint

Expected results:

 

•        Authenticated WebSocket connection works at /ws.

•        Two clients can chat in the same room.

•        A client in another room is isolated.

•        Disconnected clients are removed.

•        A WebSocket failure does not stop the backend.

•        The TUI can visibly send and receive chat messages.

 

Important checkpoint: Test WebSocket room isolation before connecting it to the full TUI navigation. A Hub that broadcasts globally or trusts the client-provided room is not complete.

 

Milestone 5 — UDP release checkpoint

Expected results:

 

•        The TUI can subscribe.

•        The admin/demo route calls gRPC to update chapters.

•        The backend broadcasts a UDP notification after the update succeeds.

•        The TUI displays the notification.

•        Unsubscribed clients do not receive the notification.

•        Unreachable receivers do not crash the backend.

 

Milestone 6 — Full TUI integration

Expected screens:

 

•        Login/Register

•        Manga Browser

•        Manga Details

•        My Library

•        Discussion Room

•        Notifications

•        Connection Status/Help

 

Network goroutines must never mutate tview widgets directly. UI updates must be dispatched through the tview event loop, such as app.QueueUpdateDraw.

 

Milestone 7 — Verification and report

The team must record real observed results for:

 

•        Normal login and wrong password.

•        Persistence after restart.

•        Search and details through gRPC.

•        Catalog service stopped or unavailable.

•        Same-user TCP synchronization.

•        Different-user TCP isolation.

•        UDP subscription and release notification.

•        WebSocket room isolation.

•        WebSocket disconnect cleanup.

•        Invalid progress.

•        Missing manga.

•        Duplicate library entry.

 

7\. Suggested weekly schedule

Week 1 — Audit and contracts

•        Review existing auth and library work.

•        Confirm repository structure.

•        Confirm database ownership.

•        Agree on protobuf and WebSocket contracts.

•        Create the catalog schema and backend API checklist.

 

Week 2 — Databases and gRPC foundation

•        Complete backend library validation and remaining CRUD operations.

•        Build catalog seed data.

•        Write and generate protobuf code.

•        Start the separate catalog service.

 

Week 3 — TCP progress synchronization

•        Implement the TCP listener and authentication.

•        Connect progress updates to TCP events.

•        Test two same-user sessions and user isolation.

 

Week 4 — gRPC gateway and UDP foundation

•        Connect backend catalog routes to gRPC.

•        Add deadlines and controlled service errors.

•        Implement UDP subscription messages and release-event design.

 

Week 5 — UDP integration

•        Complete the chapter release flow.

•        Update catalog chapters through gRPC.

•        Broadcast UDP notifications.

•        Display notifications in the TUI.

 

Week 6 — WebSocket chat

•        Complete the Hub and room isolation.

•        Add authenticated upgrade and disconnect cleanup.

•        Create the TUI discussion screen.

 

Week 7 — Full TUI workflow

•        Complete navigation and visible feedback.

•        Connect catalog, library, TCP, UDP, and WebSocket flows.

•        Ensure network events do not freeze or race the UI.

 

Week 8 — Integration hardening

•        Start all three programs from a clean environment.

•        Test the full demonstration route.

•        Fix cross-feature bugs and configuration issues.

 

Week 9 — Fault and concurrency testing

•        Run negative cases and disconnect tests.

•        Run go test \-race ./... where supported.

•        Record actual test observations.

 

Week 10 — Report and optional Redis

•        Implement Redis only if all required features are stable.

•        Create architecture and sequence diagrams.

•        Document one real defect and its fix.

•        Draft the report and README.

 

Week 11 — Final rehearsal and submission

•        Rebuild from a clean checkout.

•        Rehearse the 12–15 minute demonstration.

•        Confirm both students can explain their own code and important integration paths.

•        Package source, generated stubs, tests, seed data, README.md, REPORT.pdf, and .env.example.

 

8\. Definition of done for a feature

A feature is complete only when all of the following are true:

 

•        The code is merged into the integration branch.

•        The feature uses the agreed protocol and message contract.

•        The feature works through the connected MangaHub application where required.

•        Normal behavior has been tested.

•        At least one invalid, failure, or edge case has been tested.

•        The feature does not break existing startup commands.

•        The reviewer understands the main code path.

•        The feature has enough evidence for the final technical report.

 

A backend log saying “message sent” is not sufficient evidence. The receiving TUI must visibly show the result where the specification requires it.

 

9\. Final demonstration route

The team should be ready to demonstrate the following sequence:

 

18    Start cmd/catalog, cmd/backend, and cmd/tui.

19    Open a second TUI session.

20    Register or log in.

21    Search for manga through the TUI.

22    Open manga details returned through gRPC.

23    Add a manga to the library.

24    Update progress in one TUI.

25    Show the other same-user TUI receiving the TCP progress event.

26    Subscribe to UDP notifications.

27    Trigger a chapter release and show the TUI notification.

28    Open a discussion room and exchange WebSocket messages.

29    Show that another room does not receive the message.

30    Stop the catalog service and show a controlled error.

31    Restart the service and verify recovery.

32    Show persistence after restarting the backend.

 

10\. Report and contribution records

The report must include:

 

•        System architecture diagram.

•        Explanation of HTTP, TCP, UDP, WebSocket, and gRPC.

•        Two important end-to-end flows.

•        Test table with expected and observed behavior.

•        One real defect investigated and fixed.

•        Known limitations.

•        Each person’s contribution.

•        Three meaningful AI-assisted interactions, including at least one suggestion that was tested, corrected, or rejected.

 

The contribution record should be factual and based on commits, pull requests, reviews, tests, and completed features.

 

