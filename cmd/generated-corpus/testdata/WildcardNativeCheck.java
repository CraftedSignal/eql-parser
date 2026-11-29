import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.regex.Pattern;
import org.apache.lucene.util.automaton.CharacterRunAutomaton;
import org.apache.lucene.util.automaton.RegExp;

// Optional offline language check: arguments are actual Go-emitted operands.
// No Elastic service is involved; this checks the two underlying engines.
class WildcardNativeCheck {
    static String decode(String value) {
        return new String(Base64.getDecoder().decode(value), StandardCharsets.UTF_8);
    }
    static void check(String pattern, String value, boolean expected, int flags) {
        boolean java = Pattern.compile(pattern, flags).matcher(value).matches();
        boolean lucene = new CharacterRunAutomaton(new RegExp(pattern, RegExp.ALL,
            flags == 0 ? 0 : RegExp.ASCII_CASE_INSENSITIVE).toAutomaton()).run(value);
        if (java != expected || lucene != expected) {
            throw new AssertionError("language mismatch java=" + java + " lucene=" + lucene
                + " expected=" + expected + " value=" + value);
        }
    }
    public static void main(String[] args) {
        String any = decode(args[0]), star = decode(args[1]);
        Pattern java = Pattern.compile(any);
        CharacterRunAutomaton lucene = new CharacterRunAutomaton(new RegExp(any, RegExp.ALL).toAutomaton());
        int checked = 0;
        for (int cp = 0; cp <= Character.MAX_CODE_POINT; cp++) {
            if (cp >= Character.MIN_SURROGATE && cp <= Character.MAX_SURROGATE) continue;
            String value = "a" + new String(Character.toChars(cp)) + "b";
            if (!java.matcher(value).matches() || !lucene.run(value)) {
                throw new AssertionError("single-codepoint mismatch U+" + Integer.toHexString(cp));
            }
            checked++;
        }
        for (String value : new String[] {"ab", "axxb", "axb\n", "zaxb", "a\r\nb"}) {
            check(any, value, false, 0);
        }
        for (String value : new String[] {"abx", "a\n\r\u0085\u2028\u2029😀bx", "ab\n"}) {
            check(star, value, true, 0);
        }
        for (String value : new String[] {"ab", "zabx", "abxy"}) check(star, value, false, 0);
        check(any, "AXB", true, Pattern.CASE_INSENSITIVE);
        check(any, "AXB", false, 0);
        String literalPattern = decode(args[2]), literal = decode(args[3]);
        check(literalPattern, literal, true, 0);
        check(literalPattern, literal + "\n", false, 0);
        System.out.println("PASS " + checked + " Unicode scalar values, boundaries, literals, ASCII case");
    }
}
