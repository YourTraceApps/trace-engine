# Support for a specific app

Any app with a window can run on another of your computers. Its picture and
sound come to you, and your pointer, keys and copied text go to it. Some apps
need more. Dictation has to hear you, start from a key you press in any app,
and type where you are.

App support is that extra part, for one app at a time. Handy, a free dictation
app, is the first. It runs on a Linux computer and is used from a Mac.

## What there is to use

| An app that | Gets | Where |
|---|---|---|
| records | Your Mac's microphone, on only while the app records, and only after you allow it for that app | `Microphone.swift`, `recordings` in `sound_linux.go` |
| starts from a key | A shortcut that works in any app on your Mac | `Anywhere.swift`, `talk` in `anywhere_linux.go` |
| types into other apps | Its text, pasted into the app in front on your Mac | `Typist` in `Anywhere.swift`, `pasted` in `anywhere_linux.go` |
| shows that it is listening | A small display at the bottom of your screen | `Pill.swift` |

The Swift files are in `app/Sources/TraceEngineShell` and
`app/Sources/TraceEngineWindows`, the Go ones in `internal/appwindow`.

## How Handy works

1. You press the shortcut. The Mac sends `talk`, and opens Handy first if it
   is closed.
2. The Linux computer tells Handy to start with the signal Handy offers for
   this (`SIGUSR2`), so the shortcut set inside Handy makes no difference.
3. Handy opens the microphone. That is noticed, and your Mac's microphone
   goes on and is played to it.
4. You let go. Handy writes the text, copies it and presses Shift and Insert
   to paste. That key is caught, and the text goes back as `typed`.
5. Your Mac pastes it where you are, and puts your clipboard back.

## Adding another dictation app

1. On the Mac, add it to `anywhere` in `AppCatalog.swift`, under the name it
   has in the Apps list, in small letters.
2. On Linux, add its program's name to `dictation` in `anywhere_linux.go`, if
   it starts and stops on `SIGUSR2`. An app that is started another way needs
   a case of its own in `toggle`.
3. If it pastes with another key than Shift and Insert, `useAnywhere` has to
   catch that one.
4. Try it with the app closed, with its window closed, and with a different
   shortcut set inside it.

## Rules to keep

- The microphone is on only while the app records, and never before the
  person has allowed that app.
- An app may type only after the person has just used it.
- Speech and text are never logged.
- An older Trace Engine on the other side must still work: add messages, and
  don't change the ones there are.

## Still to do

- Showing it on Windows and Linux. The messages are the same, so this is the
  microphone, shortcut and typing on those systems.
- Apps that run on a Mac.
- Calls: the microphone for a browser or a meeting app, then the camera.
- More apps: clipboard managers, launchers and screenshot tools each need a
  different part of this.
