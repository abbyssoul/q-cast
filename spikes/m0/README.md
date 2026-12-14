# M0 checks

Throwaway programs that tested the risky parts of the plan. Results are in the
[implementation plan](../../docs/implementation-plan.md). Not production code.

    CGO_ENABLED=0 go build -o /tmp/m0 . && /tmp/m0 shot|usbreset|hotplug|tray|notify|picker

`shot` needs a pairing made with the `quaderno` tool and the tablet in network mode.
