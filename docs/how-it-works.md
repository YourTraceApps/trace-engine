# How it works

## How pooling works

Pooling is for computers you own, on the same network.

1. While its app is open, each computer announces its name on the local
   network, unless you turn that off. Press **Connect** beside the other
   one. A server with no screen is announced only during
   `trace-engine join`.
2. Both show the same six-character code. You confirm it on each.
3. From then on they recognise each other by certificate. Each computer
   pins the other's and talks to it over TLS on port 47632, which is open
   only while the computer can be found or is in a pool.

When an app asks for a model, the gateway answers on this computer if it
can, and otherwise sends the question to a paired computer that has the
model and is sharing. The app sees one address throughout.

Each computer has its own rules, set on that computer: whether it shares at
all, only when nobody is using it, not on battery, and how much of its
memory the pool may use. Rules are checked before a question's text is read,
so a computer that is not sharing takes in nothing.

Phones and laptops join by scanning a QR code shown on any computer in the
pool, then confirming a code. A phone gets its own key, which any computer
in the pool can remove.

## How combining works

When a model fits on no single computer in the pool, the computers can run
it together. Every computer works out the same plan from what each one has
free. One becomes the host and runs llama.cpp's server; the others run its
RPC worker; the host reaches each worker through a TLS tunnel between the
paired computers. Up to four computers take part, each holding a share of
the model in proportion to the memory it allows.

It is off until you turn on **Run big AI models together** on each computer
that takes part. It starts a helper program your other computers can reach, so
turn it on only with ones you trust.

Combining needs the llama.cpp helpers that the app builds ship in a `llama`
folder beside the program.

Combining is for models too big for any one of your computers. A model that
fits on one computer answers best there, so that is where it runs. It is
marked Beta when the computers differ in system or chip family.

## Jobs

See [jobs.md](jobs.md).
