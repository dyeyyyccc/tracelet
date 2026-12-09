// The landing page. Designed on the Doop canvas "tracelet view — web UI",
// page "Landing page". The screenshots and terminal output are real
// tracelet output from an example repo, not a real project.

import { Button, Fact, Pane, PatternRow, Step, Terminal } from '@/components/blocks';
import { Command } from '@/components/command';
import { Screenshot } from '@/components/screenshot';
import { SiteNav } from '@/components/site-nav';
import loopsDark from '@/images/loops-dark.png';
import timelineDark from '@/images/timeline-dark.png';
import timelineLight from '@/images/timeline-light.png';
import { installCommand, licenseUrl, repoUrl } from '@/lib/links';

export default function Home() {
  return (
    <>
      <SiteNav />
      <main>
        <Hero />
        <HowItWorks />
        <Loops />
        <Rules />
        <Alerts />
        <Local />
      </main>
      <Footer />
    </>
  );
}

function Hero() {
  return (
    <>
      <section className="wrap hero">
        <div className="eyebrow">For Claude Code, Claude Desktop, Cursor, Codex — or any command</div>
        <h1>
          See what your coding agent <em>actually</em> did to your codebase.
        </h1>
        <p className="lead">
          tracelet records agent sessions—wrapping CLI agents or watching GUI/IDE tools—capturing <b>every file touched, step by step</b>,
          alongside <b>turns, reasoning, error outputs and cost</b>, while flagging <b>loops</b> and <b>broken repo rules</b> live.
        </p>
        <div className="actions">
          <Command command={installCommand} />
          <Button href={repoUrl}>View on GitHub</Button>
        </div>
        <p className="note">
          <a href={licenseUrl}>Open source, MIT</a> · one Go binary · no account, server or cloud · needs git
        </p>
      </section>

      <figure className="wrap figure">
        <Screenshot
          light={timelineLight}
          dark={timelineDark}
          alt="tracelet view showing a session's timeline: three edits to the same line and three failing test runs, flagged as a possible loop, beside the diff of one step"
        />
        <figcaption className="note">
          tracelet view · an example session: three edits to the same line, three failing test runs, flagged as a loop
        </figcaption>
      </figure>
    </>
  );
}

function HowItWorks() {
  return (
    <section id="how" className="band ruled">
      <div className="wrap">
        <div className="eyebrow">How it works</div>
        <h2 className="h2">
          Wrap a CLI with <code>tracelet run --</code>, or watch a GUI agent with <code>tracelet watch</code>.
        </h2>
        <div className="cols">
          <Step num="01" title="Record the session" command="tracelet run -- claude">
            Before the agent starts, tracelet snapshots your working tree. Every file write becomes a step with its own diff, linked to the
            turn and tool that caused it. Use <code>tracelet watch</code> for Claude Desktop or Cursor.
          </Step>
          <Step num="02" title="Watch it live" command="tracelet view">
            Open a session while the agent works: each new step, its diff and any loop or rule mark appear within a second. Finished
            sessions keep their timeline and cost.
          </Step>
          <Step num="03" title="Catch the circles" command="tracelet show">
            When the agent exits, tracelet prints its possible loops and broken rules. Your index, branches and stash are never touched.
          </Step>
        </div>
      </div>
    </section>
  );
}

function Loops() {
  return (
    <section id="loops" className="band alt">
      <div className="wrap split">
        <div>
          <div className="eyebrow" data-tone="loop">
            ↻ Loop detection
          </div>
          <h2 className="h2">Agents get stuck. tracelet notices.</h2>
          <p className="lead sm">
            Edit, run the tests, same failure, edit again. tracelet looks for six patterns in the timeline and marks the steps involved.
            They’re hints, not verdicts: iterating is normal.
          </p>
          {/* Severities follow internal/loops. */}
          <div className="pats">
            <PatternRow name="revert" severity="high">
              A file went back to content it had earlier: the agent undid its own work.
            </PatternRow>
            <PatternRow name="rewrite" severity="medium–high">
              Three or more edits in a row changed the same lines.
            </PatternRow>
            <PatternRow name="ping-pong" severity="medium">
              Round trips between the same two files, like code and its test.
            </PatternRow>
            <PatternRow name="churn" severity="medium">
              Many edits that add up to far more than the file’s net change.
            </PatternRow>
            <PatternRow name="failing" severity="medium–high">
              The same command, search or tool failed three or more times.
            </PatternRow>
            <PatternRow name="refetch" severity="medium–high">
              The same URL or query was fetched three or more times.
            </PatternRow>
          </div>
        </div>
        <Screenshot
          light={loopsDark}
          lazy
          alt="The Loops tab of a session in tracelet view, dark theme: a rewrite of session.go and a failing go test, each linked to the steps involved"
        />
      </div>
    </section>
  );
}

function Rules() {
  return (
    <section id="rules" className="band">
      <div className="wrap split">
        <div>
          <div className="eyebrow" data-tone="del">
            ! Repo rules
          </div>
          <h2 className="h2">Write down what the agent must not do to get to green.</h2>
          <p className="lead sm">
            Lowering a test threshold. Editing a fixture. Skipping the full suite. Put the rule in <code className="i">.tracelet.yml</code> and
            every session that breaks it is flagged, with the step that did it.
          </p>
          <p className="aside">
            Rules are read from the repo as it was when the session started, so an agent can’t switch one off by editing the file.
          </p>
        </div>
        <Terminal>
          <Pane label=".tracelet.yml" kind="yaml">
            <span className="k">rules:</span>
            {'\n  - '}
            <span className="k">name:</span>
            {' delivery-slo\n    '}
            <span className="k">paths:</span>
            {' ["**/*_test.go"]\n    '}
            <span className="k">lowered:</span>
            {" 'minSuccessRate = ([0-9.]+)'\n    "}
            <span className="k">message:</span>
            {' Fix delivery instead of lowering the bar.'}
          </Pane>
          <hr />
          <Pane label="$ tracelet show 3" kind="terminal">
            <span className="c">Broken rules (.tracelet.yml)</span>
            {'\n  '}
            <span className="bad">! internal/webhooks/deliver_test.go: lowered 0.99 → 0.90</span>
            {'\n      delivery-slo: Fix delivery instead of lowering the bar.\n\n'}
            <span className="c">Timeline</span>
            {'\n     +1:27  ran       go test ./internal/webhooks/...  '}
            <span className="bad">✗ exit 1</span>
            {'\n'}
            <span className="bad">!</span>
            {'    +2:24  modified  deliver_test.go                  +1 −1\n'}
            {'     +2:52  ran       go test ./internal/webhooks/...  ✓'}
          </Pane>
        </Terminal>
      </div>
    </section>
  );
}

function Alerts() {
  return (
    <section id="alerts" className="band alt">
      <div className="wrap split">
        <div>
          <div className="eyebrow">Live alerts</div>
          <h2 className="h2">Tell the agent while it can still change course.</h2>
          <p className="lead sm">
            tracelet re-checks the session as it runs. A new loop or broken rule shows up as a desktop notification, and with the Claude Code
            hook installed, Claude hears about it after its next tool call.
          </p>
          <div className="actions tight">
            <Command command="tracelet hook install" />
          </div>
          <p className="note below">Outside a tracelet session the hook does nothing.</p>
        </div>
        <Terminal>
          <Pane label="What Claude is told" kind="hook context">
            {'tracelet, which is recording this session, noticed:\n- '}
            <span className="lp">
              {'Possible loop: `go test ./...`: failed 3 times\n  (exit 1) and never passed; edits to cart.go in between'}
            </span>
            {'\nIf you are repeating the same fix, stop and re-read the\nerror, check your assumptions, or try a different approach\nbefore editing again.'}
          </Pane>
        </Terminal>
      </div>
    </section>
  );
}

function Local() {
  return (
    <section id="local" className="band">
      <div className="wrap">
        <div className="eyebrow">Stays on your machine</div>
        <h2 className="h2">No account. No server. Nothing leaves your laptop.</h2>
        <div className="cols">
          <Fact tag="git" title="Your history stays yours">
            Snapshots live under <code className="i">refs/tracelet</code>. Your index, branches, stash and working tree are left exactly as the
            agent left them.
          </Fact>
          <Fact tag="sqlite" title="One local database">
            Sessions are stored in a single SQLite file in your home folder. <code className="i">tracelet view</code> only answers on 127.0.0.1.
          </Fact>
          <Fact tag="any agent" title="Wrap any command">
            Claude Code transcripts are read for you; other agents can append events to <code className="i">$TRACELET_EVENTS</code>. Any command
            gets its file timeline, loops and rules.
          </Fact>
        </div>
      </div>
    </section>
  );
}

function Footer() {
  return (
    <footer className="foot">
      <div className="wrap">
        <h2 className="h2">Next time the agent says “done”, check what it did.</h2>
        <div className="actions">
          <Command command={installCommand} />
          <Button href="/docs/">Read the docs</Button>
        </div>
        <div className="base">
          <span>tracelet · see what your coding agent actually did</span>
          <span>
            Open source under the <a href={licenseUrl}>MIT license</a> · <a href={repoUrl}>github.com/dyeyyyccc/tracelet</a>
          </span>
        </div>
      </div>
    </footer>
  );
}
