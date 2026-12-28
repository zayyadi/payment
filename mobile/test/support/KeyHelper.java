import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.*;
import java.security.spec.*;
import java.util.Base64;

/**
 * Test helper standing in for the Android Keystore in desktop tests: the same
 * JCA calls as SecurityModule.kt. Reads commands on stdin, one per line:
 *   gen <keyfile>             -> prints base64 SPKI public key
 *   sign <keyfile> <b64msg>   -> prints base64 DER signature (SHA256withECDSA)
 *   sha <b64data>             -> prints lowercase hex SHA-256
 */
public class KeyHelper {
    public static void main(String[] args) throws Exception {
        java.io.BufferedReader in = new java.io.BufferedReader(new java.io.InputStreamReader(System.in));
        String line;
        while ((line = in.readLine()) != null) {
            String[] p = line.split(" ");
            String out;
            switch (p[0]) {
                case "gen": {
                    KeyPairGenerator g = KeyPairGenerator.getInstance("EC");
                    g.initialize(new ECGenParameterSpec("secp256r1"));
                    KeyPair kp = g.generateKeyPair();
                    Files.write(Paths.get(p[1]), kp.getPrivate().getEncoded());
                    Files.write(Paths.get(p[1] + ".pub"), kp.getPublic().getEncoded());
                    out = Base64.getEncoder().encodeToString(kp.getPublic().getEncoded());
                    break;
                }
                case "sign": {
                    PrivateKey k = KeyFactory.getInstance("EC").generatePrivate(
                        new PKCS8EncodedKeySpec(Files.readAllBytes(Paths.get(p[1]))));
                    Signature s = Signature.getInstance("SHA256withECDSA");
                    s.initSign(k);
                    s.update(Base64.getDecoder().decode(p[2]));
                    out = Base64.getEncoder().encodeToString(s.sign());
                    break;
                }
                case "sha": {
                    byte[] d = MessageDigest.getInstance("SHA-256").digest(
                        p.length > 1 ? Base64.getDecoder().decode(p[1]) : new byte[0]);
                    StringBuilder sb = new StringBuilder();
                    for (byte b : d) sb.append(String.format("%02x", b));
                    out = sb.toString();
                    break;
                }
                default: out = "ERR";
            }
            System.out.println(out);
            System.out.flush();
        }
    }
}
