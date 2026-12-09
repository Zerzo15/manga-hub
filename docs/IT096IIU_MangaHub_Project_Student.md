International University 

IT096IIU – Netcentric 

Project 

## **INTERNATIONAL UNIVERSITY IT096IIU – NETCENTRIC PROGRAMMING** 

# **MANGAHUB PROJECT** 

Network-Centric Programming – Student Specification 

Groups of 2 | Midterm replacement: 30% | Version 3.0 

**Course:** IT096IIU — Net-Centric Programming **Assessment:** Project replacing the midterm ( **30% of the course grade** ) **Team:** 2 students | **Implementation window:** approximately 10–11 weeks **Language:** English for source code, UI labels, tests, and project documentation **Document:** Student Project Specification (single authoritative assignment) | **Version:** 3.0 

**READ THIS FIRST — The entire assignment is in this document.** 

Build **one MangaHub system** consisting of a **Go/Gin backend** , a **Go terminal user interface (TUI)** , and working **HTTP, TCP, UDP, WebSocket, and gRPC** communication. The objective is **not** to implement five unrelated protocol demos. Every required protocol must perform a real MangaHub task that can be observed during the demonstration. 

### **1. What are we building?** 

MangaHub helps users **discover manga, keep a personal reading list, track chapters, receive new-chapter notifications, and discuss manga** . It tracks _metadata and reading progress_ ; it does **not** host manga pages or copyrighted reading content. 

#### **System overview** 



<!-- Start of picture text -->
┌──────────────────────────────┐<br>│ MangaHub TUI client (Go) │<br>│ Search | Library | Chat │<br>│ Progress | Notifications │<br>└───────┬──────┬──────┬────────┘<br>│ │ │<br>HTTP/JSON ────┤ │ ├────WebSocket: live chat<br>TCP ──────────┤ │<br>UDP ─────────────────┘<br>│<br>┌───────▼──────────────────────┐<br>│MangaHub Backend (Go + Gin) │<br>│REST | TCP hub | UDP | WS │<br>│Users & progress: SQLite │<br>└─────────────┬────────────────┘<br>│gRPC / Protobuf<br>┌───────▼───────────────┐<br>│Manga Catalog Service │<br>│Go gRPC + SQLite │<br>└───────────────────────┘<br>Optional extension: Gin →Redis cache →gRPC catalog<br><!-- End of picture text -->

**Three independently runnable Go programs are required:** the tui client, the Gin backend, and the gRPC Catalog Service. The Gin backend may run its HTTP, TCP, UDP, and WebSocket listeners in one process. The **gRPC Catalog Service must be started separately** so that a real service-to-service RPC occurs. A direct Go function call is not gRPC. 

#### **Fixed technology choices** 

|Component|Required choice|What is **not** accepted as a replacement|
|---|---|---|
|Main backend|**Go + Gin** (github.com/gin-gonic/gin)|Node.js, Python, Java, or a different<br>HTTP framework|
|User-facing interface|**Go TUI using tview**|A command parser using fmt.Scan, a<br>series of shell commands, a<br>browser/web UI|
|Persistent storage|**SQLite + Go database/sql**|JSON files or in-memory data as the<br>_only_ persistent store|
|HTTP|Gin REST endpoints returning JSON|Only calling external HTTP APIs|
|TCP and UDP|Go net package|Simulating networking with local<br>function calls|
|WebSocket|Gorilla WebSocket|Polling an HTTP endpoint for chat|



Page 1 of 8 

International University 

IT096IIU – Netcentric 

Project 

|Component|Required choice|What is **not** accepted as a replacement|
|---|---|---|
|gRPC|grpc-go + Protocol Buffers|REST between the two backend<br>processes|
|Caching (optional extension)|Redis + go-redis/v9|A map mislabeled as a Redis cache|



Use the Go toolchain supported by the course labs ( **Go 1.25 or later** ). Libraries for JWT, validation, logging, or testing are allowed. Keep the architecture understandable; a microservice platform, message broker, Docker, and cloud deployment are **not** required. 

### **2. Why does each networking technology exist?** 

This table is the **technology-to-feature contract** . Read it before writing code. 

|Technology|Its **specific job** in<br>MangaHub|What students must<br>demonstrate live|Key concept being assessed|
|---|---|---|---|
|**HTTP REST**|Register/login, search<br>manga, manage the library,<br>update progress|Use the TUI to<br>search/add/update; stop and<br>restart the backend; verify<br>stored data|Request/response, methods,<br>status codes, JWT,<br>persistence|
|**TCP**|**Push a reading-progress**<br>**update to another TUI**<br>**session of the same user**|Open TUI A and TUI B under<br>one account; update a<br>chapter in A; observe B<br>update without refresh|Connection-oriented sockets,<br>message framing,<br>concurrent clients|
|**UDP**|**Deliver best-effort**<br>**new-chapter alerts** to<br>subscribed TUI clients|Subscribe through the TUI;<br>trigger a chapter release;<br>display the datagram<br>notification|Datagram communication,<br>subscription addresses,<br>timeout/loss|
|**WebSocket**|**Live discussion/chat**<br>among TUI clients|Open two TUI clients in one<br>room; send a message and<br>receive it immediately; show<br>room isolation|HTTP upgrade, full-duplex<br>communication, connection<br>lifecycle|
|**gRPC**|**Internal communication**<br>**between Gin and the**<br>**separate Manga Catalog**<br>**Service**|Search/detail from TUI →Gin<br>→actual gRPC call →catalog;<br>show what happens if the<br>catalog service is stopped|.proto contracts, generated<br>stubs, typed RPC,<br>deadlines/errors|
|**Redis cache** _(optional)_|Avoid repeated<br>gRPC/database reads for<br>manga details while keeping<br>results fresh|First detail request = MISS,<br>second = HIT; publish a new<br>chapter; next read returns<br>the updated value|Cache-aside, TTL,<br>invalidation, source of truth|



**Important distinction:** TCP and WebSocket both use long-lived connections, but **their assessed features are different** (progress synchronization versus chat). UDP is intentionally _best-effort_ : students must not claim guaranteed delivery. gRPC is **server-to-server** , so a TUI client does **not** need to connect to the catalog gRPC server directly. 

### **3. Features and acceptance criteria** 

A feature is complete only when the **user action, network path, stored state, and result** work together. A console log saying “sent” is not sufficient proof of delivery. 

#### **F01 — Accounts and login (HTTP)** 

- From the TUI, register or log in with username and password. 

- The backend validates input, stores a **hashed** password in SQLite, and issues a JWT on successful login. 

- Protected operations require a valid token. User A must not be able to read or edit user B’s library. 

- **Show:** successful login; wrong password →error; user data still exists after restart. 

#### **F02 — Manga discovery and details (HTTP →gRPC)** 

- The TUI displays a searchable, selectable list of manga, with a details panel: **title, author, genres, status, total chapters, description** . 

- Gin exposes search/details REST endpoints but obtains catalog data **through the separate gRPC service** , not by directly reading the catalog database. 

- **Show:** search by title; select one record; search with no results; stop gRPC and explain the 

Page 2 of 8 

International University 

IT096IIU – Netcentric 

Project 

#### returned service error. 

#### **F03 — Personal library and reading progress (HTTP + TCP)** 

- An authenticated user can add a manga to their library, see their library, and set its status to plan-to-read, reading, or completed. 

- Users can update current_chapter (an integer between **0 and total_chapters** ). The update is written to SQLite by the HTTP backend. 

- **After the database update succeeds** , the backend pushes a TCP event only to other connected sessions of **the same user** . The receiving TUI updates its visible progress without polling or refreshing. 

- **Show:** two simultaneous clients under one account; update A →B changes; user C does not receive user A’s private event; invalid chapter is rejected. 

#### **F04 — New chapter announcements (UDP)** 

- A logged-in TUI sends a UDP subscription/registration datagram; the server records its return address for the session. 

- A teacher/admin-triggered chapter release updates the manga’s chapter count through gRPC and makes the backend broadcast a **UDP new_chapter event** to subscribers. 

- The TUI shows an in-app notification (not merely a line in the backend log). 

- **Show:** two subscribed clients receive a new-chapter event; one unsubscribed client does not; an unavailable UDP receiver does not crash the server. 

- A minimal protected admin HTTP endpoint or a clearly documented server-side demo trigger is sufficient. A complete administration UI is **not** required. 

#### **F05 — Live discussion (WebSocket)** 

- The TUI can enter a discussion room, send a message, and display incoming messages while remaining interactive. 

- The backend uses a WebSocket Hub (or equivalent safe design) to register, broadcast, and unregister concurrent clients. 

- Messages in room X must not reach clients in room Y; disconnected clients must be removed. 

- **Show:** Alice and Bob exchange messages in general; Charlie joins a different room and cannot see general messages; Bob disconnects and the service continues. 

#### **F06 — Catalog service boundary (gRPC)** 

- Define a .proto service with at least **SearchManga, GetManga, and UpdateChapters** unary RPCs. 

- Generate real Go client/server stubs; place the Catalog Service in a **separate process** , with its catalog stored in SQLite. 

- Gin must call those RPCs for F02 and F04. Handle missing manga, invalid updates, and an unavailable service using appropriate gRPC statuses and a client deadline. 

- **Show:** a real gRPC request that serves a TUI action; invalid ID error; stop gRPC and demonstrate a controlled HTTP error instead of a hang. 

#### **F07 — Redis caching** **_(optional advanced extension)_** 

- Cache the result of **GET /api/manga/:id** in Redis with a documented TTL (recommended: **30 seconds** ). 

- Use **cache-aside** : HIT →Redis; MISS →gRPC catalog, then save to Redis. The catalog SQLite database remains authoritative. 

- Invalidate the relevant cache key **after** UpdateChapters succeeds. Expose X-Cache: HIT or MISS so behavior is inspectable. 

- **Show:** MISS →HIT →chapter release →MISS returning updated chapter count; explain how the backend behaves if Redis is unavailable. 

### **4. Minimum interface and network contracts** 

All groups must preserve these **observable behaviors** . Exact Go package names and internal structs are their choice. 

#### **Required TUI screens** 

[Login / Register] 

↓ 

[Manga Browser] ──select ──> [Manga Details] ──> [Add to Library] 

Page 3 of 8 

International University 

IT096IIU – Netcentric 

Project 

│ 

├──> [My Library] ──> [Update Chapter] ├──> [Discussion] ──> [Select Room / Send / Receive] ├──> [Notifications] (UDP incoming events) └──> [Connection Status / Help] 

Navigation must work with keyboard selection/shortcuts and visible feedback. The TUI must **remain responsive while network events arrive** . Receiving goroutines must dispatch view changes safely through the TUI event loop; do not write to widgets unsafely from a network goroutine. 

**Not a TUI:** printing 1. Search 2. Library and then waiting on fmt.Scan after every command. Startup commands such as go run ./cmd/tui are, of course, allowed. 

#### **Required HTTP endpoints (recommended contract)** 

|Method|Path|Purpose|
|---|---|---|
|POST|/api/auth/register|Create an account|
|POST|/api/auth/login|Return JWT|
|GET|/api/manga?q=...|Search catalog **through gRPC**|
|GET|/api/manga/:id|Manga details **through gRPC**,<br>optionally Redis|
|GET|/api/library|List authenticated user’s manga|
|POST|/api/library|Add manga to authenticated user’s<br>library|
|PUT|/api/library/:mangaId/progress|Save reading progress; publish TCP<br>event|
|POST|/api/admin/manga/:id/release|Admin/demo release →gRPC update →<br>UDP alert|
|GET|/api/health|Backend health check|
|GET|/ws|Authenticated WebSocket upgrade for<br>discussion|



HTTP responses must use JSON and appropriate statuses: 400 invalid input, 401 unauthenticated, 403 forbidden, 404 unknown manga, 409 conflicting registration, 503 unavailable catalog. TUI requests must use a **running backend** , not embedded/sample responses. 

#### **Message contract (JSON examples, adapt field names consistently)** 

**TCP: one JSON object per newline** ; the first client message authenticates the session. This framing rule is required because TCP is a byte stream, not a message queue. 

{"type":"progress_updated","manga_id":"one-piece","chapter":25,"version":2} 

**UDP: one JSON object per datagram** ; subscribe/unsubscribe and notification message types are required. 

{"type":"new_chapter","manga_id":"one-piece","chapter":26} 

**WebSocket: JSON messages with a room field;** enforce room membership server-side. 

{"type":"chat","room":"general","text":"Chapter 26 is out!"} 

**gRPC:** requests and responses must follow the committed .proto file. The Gin-to-gRPC path requires deadlines; the client must not wait forever after the catalog process stops. 

Suggested localhost ports (configurable): **HTTP + WS 8080; TCP 9090; UDP 9091; gRPC 9092; Redis 6379** . Avoid hardcoding addresses throughout the project. 

### **5. Scope limits and data model** 

**Minimum dataset: 30 distinct manga records** , across at least **four genres** , with the fields in F02. A provided/locally maintained seed JSON file may be imported into SQLite at startup **only if the catalog is empty** . External metadata APIs are optional. No bulk scraping, copyrighted manga pages, recommender, payment, social network, or cloud deployment is required. 

Required persisted concepts: 

Page 4 of 8 

International University 

IT096IIU – Netcentric 

Project 

|Data|Owner|Minimum fields|
|---|---|---|
|users|Gin backend SQLite|id, username, password_hash, created_at|
|user_library|Gin backend SQLite|user_id, manga_id, status,|
|||current_chapter, updated_at, version|
|manga|gRPC Catalog SQLite|id, title, author, genres, status,|
|||total_chapters, description|



Use database constraints to prevent duplicate (user_id, manga_id) library entries. The **version** is a monotonically increasing server-side value for each progress record and helps demonstrate ordering; full conflict-resolution machinery is optional. Do not trust a client-supplied user ID instead of the verified identity. 

### **6. Assessment: letter-grade performance levels** 

The project replaces the midterm and is worth **30% of the course grade** . The instructor normally evaluates the project holistically using **letter grades** , rather than adding up points for every endpoint. The course may convert letter grades to numerical scores after evaluating the class; the conversion and final score follow the course’s official grading policy. 

**What counts as evidence:** (1) a live, connected implementation, (2) the required **Technical Report** , and (3) both students’ explanations and responses to questions. An attractive TUI or a long report does not compensate for networking features that do not run. 

|Grade|Performance anchor|What the instructor should observe|
|---|---|---|
|**Below B-**|Substantially incomplete|No reproducible end-to-end<br>application; substantial required work<br>missing; or a serious inability to<br>demonstrate the submitted work.|
|**B- — Basic**|Some useful core functions work|Go TUI connects to a Go/Gin REST<br>backend; registration/search/library<br>works in part, but important protocols<br>or workflows are missing.|
|**B — Developing**|Meaningful but incomplete integration|TUI, persistence, and several protocol<br>features work; at least one major<br>required protocol or feature is<br>incomplete or unreliable.|
|**B+ — Competent**|Required networking breadth is<br>achieved|**All five required protocols** are used<br>for their **assigned MangaHub**<br>**features** through the working TUI;<br>basic user workflows and persistence<br>work. Some robustness issues may<br>remain.|
|**A- — Good**|Integrated, reliable behavior|Meets B+; multiple-client workflows,<br>isolation, validation, disconnect<br>handling, and service-unavailable<br>behavior work; report explains<br>important choices.|
|**A — Very Good**|Strong verification and technical<br>ownership|Meets A-; systematic tests, meaningful<br>failure/debug evidence, defensible<br>protocol choices, and **both students**<br>explain implementation and limitations<br>convincingly.|
|**A+ — Excellent**|Exceptional depth and adaptability|Meets A; convincingly handles<br>challenging faults, concurrent<br>behavior, a live change, or **correctly**<br>**implemented Redis caching**, with<br>testable evidence and clear reasoning.<br>Redis is **not mandatory** for A/A+.|



These anchors define the **minimum kind of observable evidence** , not automatic marks. Stronger or weaker cohorts may affect distinctions _within_ these anchors, but every group is judged against the same published core requirements. The instructor may assign grades below B- where appropriate. 

Page 5 of 8 

International University 

IT096IIU – Netcentric 

Project 

#### **Important grade decisions** 

- **Go + Gin backend and Go tview TUI are mandatory.** Replacing either with a different stack fails a core constraint and cannot be treated as a complete B+ project. 

- **All five protocols must perform real MangaHub work** for **B+ or above** . A standalone TCP echo, UDP ping, gRPC calculator, or WebSocket demo does not count as completing its MangaHub feature. 

- **Redis is optional** and does not automatically produce an A+. An excellent networked system with strong fault/concurrency verification can also achieve A+. 

- **The report is required** , but a polished report cannot replace a working demo. An absent or generic report limits evidence for grades A-/A/A+. 

- Assessment includes **both students’ understanding** . If there is clear, documented evidence of substantially unequal ownership, the instructor may adjust individual grades. 

#### **Aim for a grade: student roadmap** 

|Target|Priorities|
|---|---|
|**B- / B**|Make the Go TUI, Gin API, SQLite, and several protocol<br>workflows demonstrably work. Identify unfinished items<br>honestly.|
|**B+**|Complete **F01–F06** and show all five integrated protocols,<br>not merely isolated network tests.|
|**A- / A**|Focus on correct behavior with multiple clients,<br>failure/disconnect cases, meaningful tests, and technical<br>explanation.|
|**A+**|Show exceptional **depth**: fault injection, concurrency<br>verification, live adaptation, or well-verified Redis<br>cache-aside behavior.|



### **7. Required Technical Report — replaces a written midterm component** 

Submit **one PDF report in English** , approximately **4–5 pages of main content** , excluding a cover page, references, and brief appendices. This is a **technical reasoning and verification report** , **not** a user manual or a code listing. The goal is to show _why_ each technology is present, _how_ its MangaHub feature works, _what was tested_ , and _what limitations remain_ . 

|Section|Required content|Suggested space|
|---|---|---|
|**1. System Architecture**|One labeled architecture diagram with<br>TUI, Gin, TCP, UDP, WebSocket, gRPC<br>catalog, SQLite (Redis if used). State<br>the independent processes and data<br>ownership.|~1 page|
|**2. Why These Technologies?**|A mapping of **HTTP, TCP, UDP,**<br>**WebSocket, gRPC** (and Redis if used)<br>to **actual features**; for each, explain<br>why this protocol was chosen and one<br>meaningful limitation or alternative.|~1 page|
|**3. Implementation & Verification**|Two important end-to-end interaction<br>flows (sequence diagrams or annotated<br>flow diagrams); compact test table<br>with **expected vs observed** results for<br>normal/edge/failure cases and multiple<br>clients.|~1–2 pages|
|**4. Challenges, Reflection &**<br>**Contributions**|One real technical defect or failure<br>investigated (symptom →cause →fix →<br>retest); known limitations; each<br>member’s contribution; a brief record<br>of **three meaningful AI-assisted**<br>**interactions**, including at least one<br>verification/review decision.|~1 page|



**Mandatory explanation in Section 2:** for each protocol, write **Feature →Data flow →Why this technology →What can fail** . For example, a TCP paragraph must explain why the second TUI receives a progress event, what makes TCP a stream, and what the program does on disconnection. Statements such as “TCP is reliable and gRPC is fast” without a specific design and evidence are insufficient. 

Page 6 of 8 

International University 

IT096IIU – Netcentric 

Project 

**Evidence rules:** The report should point to reproducible tests and the real system, not fabricated outputs. Diagrams must match the code and ports actually used. Include no more than a few useful screenshots; prioritize architecture, traces, cases, and analysis. A report that simply reproduces the project specification or screenshots of terminal output is not sufficient. 

**Example verification record (format only)** 

|Feature / protocol|Test input or condition|Expected|Actual observation|
|---|---|---|---|
|Progress / TCP|Two sessions, same user; A<br>updates chapter 12|B displays chapter 12<br>without refresh|Record your measured result|
|Chat / WebSocket|A/B in room 1, C in room 2|C does not receive room 1<br>message|Record your measured result|
|Catalog / gRPC|Stop catalog process; search<br>again|TUI shows bounded,<br>controlled service error|Record your measured result|



Write the **real observed results** . If a test fails, say so and explain why. The report is evaluated as evidence of understanding, not by its length. 

### **8. Live demonstration and ownership check** 

**Plan for approximately 12–15 minutes per group** (the instructor may modify the order): 

|Stage|Time Expected evidence|
|---|---|
|**Live system demo**|~7 min Run the real TUI and backend<br>components; show each required<br>protocol through MangaHub<br>features.|
|**Technical Q&A**|~3 min Each student explains at least one<br>networking decision, failure mode,<br>or code path.|
|**Small adaptation / debug**<br>**challenge**|~2–5 min Diagnose, propose, test, or<br>implement a _small_ requirement<br>change; both students participate.|



#### **Demonstration route (be ready for reordered checks)** 

1. Start **three separate programs** : Catalog gRPC Service, Gin backend, and TUI; open a second TUI session. 

2. **HTTP + SQLite:** log in, search through the TUI, add a manga, update the personal library, and show persistent state. 

3. **TCP:** two TUI sessions of the same account; change progress in A; verify B updates without manual refresh. Check isolation from a different account. 

4. **UDP:** register for chapter alerts, trigger a demo chapter release, and show notifications arriving **inside the TUI** . 

5. **WebSocket:** send live room chat messages between clients; verify that another room is isolated and disconnect does not break the Hub. 

6. **gRPC:** explain the request path TUI →Gin → **separate catalog process** ; stop the catalog and show a bounded error; restart it. 

7. **Persistence and testing:** show restart behavior and at least one real failed/invalid-input test. If Redis is implemented, show cache **MISS →HIT →update →MISS** with fresh data. 

**Minimum test coverage to prepare:** normal and negative/edge test for **each required protocol** ; one concurrent two-client test; one restart/persistence test; one unauthorized-user test. Automated Go tests are recommended (go test ./..., and go test -race ./... on supported systems). Explain any environmental limitation honestly. 

**Sample live challenges:** reject progress above total_chapters; explain a missing TCP newline delimiter; identify why an unregistered UDP receiver gets no notifications; remove a disconnected WebSocket client; add a bounded gRPC timeout; invalidate an outdated manga cache entry. No surprise multi-day feature will be expected within a short demonstration. 

**Attendance:** both students must attend unless an exception is approved in advance. An unexcused absence at the demo follows the original project rule of **zero for the project** . 

Page 7 of 8 

International University 

IT096IIU – Netcentric 

Project 

### **9. Submission, milestones, and AI policy** 

#### **Suggested schedule (not separate graded submissions)** 

|Weeks|Work|What should run|
|---|---|---|
|**1–2**|Go module layout, SQLite schemas,<br>basic TUI and Gin|Login, search, library baseline|
|**3–4**|TCP progress sync; UDP notification|Two TUI sessions, live datagram event|
|**5–6**|Separate gRPC catalog; WebSocket<br>discussion|Real Gin-to-gRPC call, chat rooms|
|**7–8**|Wire all features into the TUI|F01–F06 end-to-end|
|**9–10**|Verify, repair faults, optionally Redis|Repeatable tests and report evidence|
|**10–11**|Clean demo setup and final report|Fresh startup + 12–15 minute<br>demonstration|



#### **Deliverables** 

Submit **one** archive named GroupXX_MangaHub.zip via Blackboard by **23:59 on the announced demo day** , unless the instructor announces another deadline. The archive contains: 

- Go source for cmd/tui, cmd/backend, and cmd/catalog (or equivalent); Go modules/dependency locks; .proto and generated stubs; seed data/schema and tests. 

- **REPORT.pdf — mandatory** (Section 7). 

- **README.md — short run guide only** : prerequisites, commands to launch each process, ports, required services, demo accounts and known limitations. 

- A small sample configuration such as .env.example **without secrets** . Do not submit real tokens/passwords or generated database files containing personal data. 

**The assignment specification is a single document: this file.** README.md and REPORT.pdf are the team’s outputs, not additional requirement documents; the separate instructor Teacher Notes are not given to students. 

#### **AI collaboration** 

AI tools are **allowed for design help, implementation, debugging, tests, and review** , but students remain accountable. Think through key design choices before delegating; verify generated code using actual tests; acknowledge three meaningful AI uses in the report, especially one suggestion that was tested, corrected, or rejected. Long chat transcripts are not necessary. During live ownership questions, the instructor may require an **AI-off** explanation. 

**Final rule:** A feature counts when it works in the connected MangaHub application and the pair can explain the network behavior. Five isolated protocol demos are not five finished features. 

#### **Final student checklist** 

- **Go + Gin backend** , **Go tview TUI** , and independently running **gRPC Catalog Service** . 

- **HTTP:** authentication, manga search, personal library, persistence. 

- **TCP:** two same-user TUI sessions synchronize progress without polling. 

- **UDP:** subscribed TUI shows new-chapter datagram notifications. 

- **WebSocket:** room chat, isolation, and disconnect cleanup. 

- **gRPC:** Gin calls the catalog service; errors and deadlines are handled. 

- **SQLite:** restart retains application data. 

- **Technical Report PDF:** architecture, mapping, verification, real defect, contributions, AI record. 

- **Both students:** live demo, technical explanation, and small adaptation/debug response. 

- **Optional advanced evidence:** Redis correctness or exceptional fault/concurrency validation. 

Page 8 of 8 

