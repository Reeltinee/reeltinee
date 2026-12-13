# Dolby Vision test RPU

`profile8.rpu` is one Dolby Vision profile 8.1 RPU in dovi_tool's form (a
start code, then the RPU from its 0x19 prefix). It is
`assets/tests/profile8.bin` from [dovi_tool](https://github.com/quietvoid/dovi_tool)
(MIT License, Copyright (c) quietvoid), unchanged.

`real_dovi_test.go` appends it to every picture of a generated HEVC film,
so x265 can write a profile 8.1 film the server's remux is tested on.
