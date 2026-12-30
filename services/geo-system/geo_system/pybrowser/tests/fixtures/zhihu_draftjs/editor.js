const React = require('react');
const ReactDOM = require('react-dom');
const {
  ContentState, Editor, EditorState, convertFromHTML, convertToRaw,
} = require('draft-js');

class FixtureEditor extends React.Component {
  constructor(props) {
    super(props);
    this.state = { editorState: EditorState.createEmpty() };
    window.__draftFixtureModel = () => convertToRaw(this.state.editorState.getCurrentContent());
    window.__draftFixtureRestore = (html) => {
      const { contentBlocks, entityMap } = convertFromHTML(html);
      this.setState({
        editorState: EditorState.createWithContent(
          ContentState.createFromBlockArray(contentBlocks, entityMap),
        ),
      });
    };
  }

  render() {
    return React.createElement(Editor, {
      editorState: this.state.editorState,
      onChange: (editorState) => this.setState({ editorState }),
    });
  }
}

ReactDOM.render(React.createElement(FixtureEditor), document.getElementById('root'));
