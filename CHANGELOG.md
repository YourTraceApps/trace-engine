# Changelog

## 0.4.3

- **Connect another app:** make an address and key in Settings › Connected for
  an app that has no Connect Trace button.
- **Room for each model:** in AI Models, choose how much each model can take in
  at once, or leave it on Automatic, which gives it as much as suits your
  computer's memory. It was 16,384 tokens for every model.
- Apps can see how much room each model has (`context_length` in the model
  list), and a long question goes to a computer with room for it.
- When the computer with a model is away, another model answers straight away:
  the closest in size on this computer, instead of the largest. Asking for a
  model by name no longer waits for a computer that is asleep and then fails.
- Deleting a model also deletes the copies Trace Engine made of it.
- **Computers** shows how a big AI model is split between your computers, and
  how much of it each one holds.
- The model list apps read now marks an online model as the default when it's
  the one you chose.
- Apps are no longer told the AI engine is off just after another request was
  cancelled.
- An app that reconnects keeps its old key until the new one has reached it, so
  a dropped connection no longer leaves it without one.
- Quitting on Windows clears the port file, so Connect Trace opens Trace Engine
  again afterwards. The Swift, Python and TypeScript kits also check that
  something answers on the port first.
- Pressing Connect Trace while Trace Engine is turned off turns it on.
- When an app asks to connect on a Mac, you see its logo or first letter.
- Coding tools get their larger context however their name is typed.
- The Apps page says what a Windows computer can do.
- Phones are let in sooner after they pair.
- The Connect Trace button for SwiftUI shows its outline in dark mode.

## 0.4.2

- Choosing a model on another computer now shows as the one in use. It was
  saved and used before, but the page kept showing the old one.

## 0.4.1

- A computer that was already asleep when you updated or restarted now gets a
  Wake button too, and shows its cores, memory and models once this version
  has heard from it.
- Computers says when one of your computers has an older or newer Trace Engine.
  0.3.0 and 0.4.0 both work with this version:
  [what works with which](docs/guide.md#which-versions-work-together).

## 0.4.0

Use whole apps on your other computers.

- **Apps:** see every app you have, and choose which computer each one runs on.
  Its window opens on yours, with sound, copy and paste.
- Open a moved app the way you always did, from its usual icon.
- On a Mac, each one is in the Dock under its own name, such as "Firefox via
  Trace Engine".
- Add apps to a Linux computer from yours: from its app store, from a maker's
  download link, or a website in a window of its own.
- Take your Firefox logins with you, and open the links you click in a browser
  that runs on another computer (Mac).
- **Storage:** keep files in a folder on another computer and open it like a
  drive.
- Add a Linux server from your own computer over SSH, with nothing to do on
  the server.
- **Jobs run about eight times faster** when they are heavy on the processor.
  Each piece now has a process of its own.
- The AI Models page and apps such as Trace Chat list the models on your other
  computers, and say which computer has each one and which one answered.
- **A computer stays awake while it shares** and is plugged in, so it's there
  when your others need it. The screen can still turn off, and there's a switch.
- **Wake a computer that is asleep:** it happens by itself when you use a
  model, app or folder there, and there's a Wake button. The computer has to
  allow waking over the network.
- If a computer goes to sleep before it has answered, another one answers.
- **Running one big AI model on several computers is now off until you turn it
  on**, on each computer that takes part. If you used it in 0.3.0, turn on
  "Run big AI models together" under Computers. It starts a helper
  program your other computers can reach, so use it only with ones you trust.
- Security: built with Go 1.26.12, and a bad picture from another computer
  can't close an app's window.
- Printers no longer show among the computers on your network.
- Activity shows when an app was opened on another computer.
- Opening the Mac app again shows its window, and only one copy runs at a time.
- The log stays small.

Apps can run on a Mac or a Linux computer, and show on a Mac, Windows or Linux
one. It is new, so please
[say how it goes](https://github.com/YourTraceApps/trace-engine/issues/new/choose)
on yours, Windows above all.

## 0.3.0

The first public version.

- See the computers on your network and connect them with one click and a code.
- See everything they add up to, and what each one is doing.
- See which of your computers did the work for each app, under Activity.
- Activity remembers every answer and job, by day and by app, until you clear it.
- Click an app in Activity to see what it asked lately. That part is never saved.
- Open a connected app from Trace Engine (Mac).
- Run AI models on your own computers and approve the apps that use them.
- Send each question to the best computer that's free.
- Run one model on up to four computers together.
- Run models larger than your computer's memory, using its storage too.
- Run your own programs across your computers, each sealed off.
- Use several online services, named and ordered your way (Mac).
- Use a Linux server with no screen, from the command line.
- See the free storage on each computer.
