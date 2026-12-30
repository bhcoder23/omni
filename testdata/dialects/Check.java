import java.io.StringReader;
import java.nio.file.Files;
import java.util.LinkedHashSet;
import java.nio.file.Path;

import org.apache.calcite.config.Lex;
import org.apache.calcite.sql.parser.SqlParseException;
import org.apache.calcite.sql.parser.SqlParser;
import org.apache.flink.sql.parser.impl.FlinkSqlParserImpl;
import org.apache.flink.sql.parser.validate.FlinkSqlConformance;

import org.apache.spark.sql.execution.SparkSqlParser;
import org.apache.spark.sql.catalyst.parser.ParseException;

// Grammar checks only. Neither parser resolves tables or executes a statement.
class Check {
    static final SparkSqlParser SPARK = new SparkSqlParser();

    static boolean spark(String sql) throws Exception {
        try {
            SPARK.parsePlan(sql);
            return true;
        } catch (Exception e) {
            if (e instanceof ParseException) return false;
            throw e;
        }
    }

    static boolean flink(String sql) {
        var config = SqlParser.config().withParserFactory(FlinkSqlParserImpl.FACTORY)
                .withConformance(FlinkSqlConformance.DEFAULT).withLex(Lex.JAVA)
                .withIdentifierMaxLength(256);
        try {
            return SqlParser.create(sql, config).parseStmtList().size() == 1;
        } catch (SqlParseException e) {
            return false;
        }
    }

    public static void main(String[] args) throws Exception {
        if (args.length == 1 && args[0].equals("--keywords")) {
            var meta = new FlinkSqlParserImpl(new StringReader("")).getMetadata();
            meta.getTokens().stream().filter(meta::isReservedWord).sorted().forEach(System.out::println);
            return;
        }
        if (args.length > 0) {
            var queries = new LinkedHashSet<String>();
            for (String file : args) {
                for (String line : Files.readAllLines(Path.of(file))) {
                    if (line.startsWith("#") || line.isBlank()) continue;
                    queries.add(line.split("\t", 5)[4]);
                }
            }
            for (String sql : queries) {
                String s, f;
                try {
                    s = spark(sql) ? "accept" : "reject";
                } catch (Exception e) {
                    s = "unknown";
                    System.err.println("Spark: " + e.getClass().getName());
                }
                try {
                    f = flink(sql) ? "accept" : "reject";
                } catch (RuntimeException e) {
                    f = "unknown";
                    System.err.println("Flink: " + e.getClass().getName());
                }
                System.out.println(s + "\t" + f + "\t" + sql);
            }
            return;
        }
        int count = 0;
        int differences = 0;
        for (String line : Files.readAllLines(Path.of("cases.tsv"))) {
            if (line.startsWith("#") || line.isBlank()) continue;
            var fields = line.split("\t", 3);
            String sql = fields[2];
            String s = spark(sql) ? "accept" : "reject";
            String f = flink(sql) ? "accept" : "reject";
            if (!fields[0].equals(s) || !fields[1].equals(f)) {
                differences++;
                System.err.println(s + "\t" + f + "\t" + sql);
            }
            count++;
        }
        System.out.printf("%d statements, %d differences%n", count, differences);
        if (count == 0 || differences != 0) System.exit(1);
    }
}
