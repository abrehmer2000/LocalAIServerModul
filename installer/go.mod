// The installer is a separate module on purpose: it must never import the
// KI-Basis core (module "localaiserver"). It talks to the core only through
// its command line and HTTP interfaces. See docs/ARCHITEKTUR.md.
module localaiserver/installer

go 1.26.0

require golang.org/x/sys v0.50.0
