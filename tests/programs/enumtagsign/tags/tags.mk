// Why: the imported half of the enumtagsign run test: an enum's tag type is
// read from another module's declaration.
// What: payload-free enums with a signed tag type of every width, one with
// an unsigned tag as a control, and consts widened from them here.
// How: exported enums and consts, named from main.mk as tags.S8 and so on.

export enum S8: i8 {
    Zero
    Neg = -1
    Min = -128
    Max = 127
}

export enum S16: i16 {
    Lo = -300
    Hi = 2
}

export enum S32: i32 {
    Lo = -100000
    Hi = 7
}

export enum S64: i64 {
    Lo = -5000000000
    Hi = 1
}

export enum SInt: int {
    Lo = -2
    Hi = 3
}

export enum U8: u8 {
    Lo
    Hi = 255
}

export const Neg8: i64 = i64(S8.Neg)
export const Lo16: int = int(S16.Lo)
