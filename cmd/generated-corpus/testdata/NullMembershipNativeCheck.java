import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import org.apache.lucene.analysis.Analyzer;
import org.apache.lucene.analysis.Tokenizer;
import org.apache.lucene.document.Document;
import org.apache.lucene.document.Field;
import org.apache.lucene.document.StoredField;
import org.apache.lucene.document.StringField;
import org.apache.lucene.index.DirectoryReader;
import org.apache.lucene.index.IndexWriter;
import org.apache.lucene.index.IndexWriterConfig;
import org.apache.lucene.search.BooleanClause;
import org.apache.lucene.search.BooleanQuery;
import org.apache.lucene.search.IndexSearcher;
import org.apache.lucene.search.MatchAllDocsQuery;
import org.apache.lucene.search.MatchNoDocsQuery;
import org.apache.lucene.search.Query;
import org.apache.lucene.search.ScoreDoc;
import org.apache.lucene.search.TermInSetQuery;
import org.apache.lucene.store.ByteBuffersDirectory;
import org.apache.lucene.util.BytesRef;

/** Executes the finite Lucene residual queries over one index. */
public class NullMembershipNativeCheck {
    private static void add(IndexWriter writer, String id, String value) throws IOException {
        Document document = new Document();
        document.add(new StoredField("id", id));
        if (value != null) {
            document.add(new StringField("a", value, Field.Store.NO));
        }
        writer.addDocument(document);
    }

    private static String results(IndexSearcher searcher, Query query) throws IOException {
        List<String> ids = new ArrayList<>();
        for (ScoreDoc hit : searcher.search(query, 6).scoreDocs) {
            ids.add("\"" + searcher.storedFields().document(hit.doc).get("id") + "\"");
        }
        return "[" + String.join(",", ids) + "]";
    }

    public static void main(String[] args) throws Exception {
        if (args.length != 0) {
            throw new IllegalArgumentException("no arguments expected");
        }
        try (Analyzer analyzer = new Analyzer() {
                 @Override
                 protected TokenStreamComponents createComponents(String fieldName) {
                     return new TokenStreamComponents(new Tokenizer() {
                         @Override
                         public boolean incrementToken() { return false; }
                     });
                 }
             };
             ByteBuffersDirectory directory = new ByteBuffersDirectory()) {
            try (IndexWriter writer = new IndexWriter(directory, new IndexWriterConfig(analyzer))) {
                add(writer, "missing", null);
                add(writer, "null", null);
                add(writer, "empty", "");
                add(writer, "yes", "yes");
                add(writer, "other", "other");
                add(writer, "string-null", "null");
            }
            try (DirectoryReader reader = DirectoryReader.open(directory)) {
                IndexSearcher searcher = new IndexSearcher(reader);
                Query terms = new TermInSetQuery("a", new BytesRef("yes"));
                Query complement = new BooleanQuery.Builder()
                    .add(new MatchAllDocsQuery(), BooleanClause.Occur.MUST)
                    .add(terms, BooleanClause.Occur.MUST_NOT)
                    .build();
                System.out.println("{\"EMPTY\":" + results(searcher, new MatchNoDocsQuery())
                    + ",\"TERMS\":" + results(searcher, terms)
                    + ",\"COMPLEMENT\":" + results(searcher, complement) + "}");
            }
        }
    }
}
